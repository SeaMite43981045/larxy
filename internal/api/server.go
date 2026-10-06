package api

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/SeaMite43981045/larxy/internal/accountsvc"
	"github.com/SeaMite43981045/larxy/internal/config"
	"github.com/SeaMite43981045/larxy/internal/rbac"
	"github.com/SeaMite43981045/larxy/internal/store"
	"github.com/SeaMite43981045/larxy/internal/web"
)

// Login throttling defaults. Eight failures per address per five minutes makes
// online guessing impractical while leaving an administrator ample room for
// typos; a successful login clears the counter.
const (
	loginAttemptLimit  = 8
	loginAttemptWindow = 5 * time.Minute
)

// Options are the Server's dependencies.
type Options struct {
	Store   *store.Store
	Config  config.Config
	Logger  *slog.Logger
	Version string
	Commit  string
	Started time.Time
	// Now is injectable for tests. nil means time.Now.
	Now func() time.Time
	// Accounts administers panel accounts and roles. nil disables the account
	// endpoints entirely, which is what a control-plane-only build would have.
	Accounts *accountsvc.Service

	// Panel is the read side of the Minecraft data plane. nil means the data
	// plane is not running, which is the honest answer for a control-plane-only
	// build.
	Panel *PanelData
}

// Server is the panel's HTTP control plane.
type Server struct {
	store  *store.Store
	logger *slog.Logger
	cfg    config.Config

	version string
	commit  string
	started time.Time
	nowFn   func() time.Time

	trustedProxies []*net.IPNet
	sessionTTL     time.Duration
	loginLimiter   *loginLimiter
	dashboardBuilt bool
	panel          *PanelData
	accounts       *accountsvc.Service

	mux     *http.ServeMux
	handler http.Handler
}

// New builds the panel server, including its middleware chain.
func New(opts Options) (*Server, error) {
	if opts.Store == nil {
		return nil, fmt.Errorf("api: Store is required")
	}
	if opts.Logger == nil {
		return nil, fmt.Errorf("api: Logger is required")
	}
	started := opts.Started
	if started.IsZero() {
		started = time.Now()
	}

	trusted, err := parseTrustedProxies(opts.Config.Panel.TrustedProxies)
	if err != nil {
		return nil, err
	}

	s := &Server{
		store:          opts.Store,
		logger:         opts.Logger,
		cfg:            opts.Config,
		version:        opts.Version,
		commit:         opts.Commit,
		started:        started,
		nowFn:          opts.Now,
		trustedProxies: trusted,
		sessionTTL:     opts.Config.SessionTTL(),
		loginLimiter:   newLoginLimiter(loginAttemptLimit, loginAttemptWindow),
		dashboardBuilt: web.Built(),
		panel:          opts.Panel,
		accounts:       opts.Accounts,
		mux:            http.NewServeMux(),
	}
	s.routes()

	// Middleware order, outermost first:
	//   recover       - a panic must never take the process down
	//   logging       - records the final status of everything below
	//   CSRF          - rejects cross-site state-changing requests
	//   request info  - resolves client IP and scheme for handlers
	var h http.Handler = s.mux
	h = s.withRequestInfo(h)

	csrf := http.NewCrossOriginProtection()
	for _, origin := range opts.Config.Panel.PublicURLs {
		if err := csrf.AddTrustedOrigin(origin); err != nil {
			return nil, fmt.Errorf("api: panel.public_urls entry %q is unusable: %w", origin, err)
		}
	}
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.logger.Warn("cross-origin request rejected",
			"method", r.Method, "path", r.URL.Path,
			"origin", r.Header.Get("Origin"), "host", r.Host)
		writeError(w, s.logger, http.StatusForbidden, "cross-origin request rejected")
	}))
	h = csrf.Handler(h)

	h = s.withLogging(h)
	h = s.withRecover(h)
	s.handler = h

	return s, nil
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// DashboardBuilt reports whether the embedded assets are a real frontend build
// rather than the committed placeholder.
func (s *Server) DashboardBuilt() bool { return s.dashboardBuilt }

func (s *Server) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	// Any signed-in account may read and change its own password, so this needs a
	// session but no particular permission.
	s.mux.HandleFunc("GET /api/auth/me", s.requireAuth(s.handleMe))
	s.mux.HandleFunc("POST /api/auth/password", s.requireAuth(s.handleChangeOwnPassword))

	// Why each endpoint states its permission instead of deriving one from the
	// path: a rule inferred from the URL shape would grant whatever a future path
	// happens to resemble, and the mistake would be invisible at the call site.
	s.mux.HandleFunc("GET /api/status",
		s.requireAuth(s.requirePermission(rbac.DashboardView, s.handleStatus)))

	s.mux.HandleFunc("GET /api/overview",
		s.requireAuth(s.requirePermission(rbac.DashboardView, s.handleOverview)))
	s.mux.HandleFunc("GET /api/instances",
		s.requireAuth(s.requirePermission(rbac.InstancesView, s.handleInstances)))
	s.mux.HandleFunc("GET /api/instances/{name}",
		s.requireAuth(s.requirePermission(rbac.InstancesView, s.handleInstance)))
	s.mux.HandleFunc("GET /api/routes",
		s.requireAuth(s.requirePermission(rbac.RoutesView, s.handleRoutes)))
	// Live players are instance detail, so they follow instances.view.
	s.mux.HandleFunc("GET /api/sessions",
		s.requireAuth(s.requirePermission(rbac.InstancesView, s.handleSessions)))
	// The connection log. Its own permission, because it carries client addresses
	// and player names across every route rather than only what is live now.
	s.mux.HandleFunc("GET /api/logs",
		s.requireAuth(s.requirePermission(rbac.LogsView, s.handleLogs)))
	// Sampled history for the dashboard charts, under the dashboard's own
	// permission: it is the same information, an hour older, and anyone allowed to
	// see the dashboard is allowed to see what it looked like before.
	s.mux.HandleFunc("GET /api/metrics",
		s.requireAuth(s.requirePermission(rbac.DashboardView, s.handleMetrics)))
	// The configuration self-check, under the dashboard permission: it is what the
	// dashboard needs in order to say whether what it is showing can work.
	s.mux.HandleFunc("GET /api/diagnostics",
		s.requireAuth(s.requirePermission(rbac.DashboardView, s.handleDiagnostics)))

	// Configuration writes. Being non-GET, they are already covered by the
	// cross-origin protection middleware; the session check runs first so an
	// anonymous caller is told to sign in rather than being rejected as CSRF.
	s.mux.HandleFunc("POST /api/instances",
		s.requireAuth(s.requirePermission(rbac.InstancesWrite, s.handleCreateInstance)))
	s.mux.HandleFunc("PUT /api/instances/{name}",
		s.requireAuth(s.requirePermission(rbac.InstancesWrite, s.handleUpdateInstance)))
	s.mux.HandleFunc("DELETE /api/instances/{name}",
		s.requireAuth(s.requirePermission(rbac.InstancesWrite, s.handleDeleteInstance)))
	s.mux.HandleFunc("POST /api/routes",
		s.requireAuth(s.requirePermission(rbac.RoutesWrite, s.handleCreateRoute)))
	s.mux.HandleFunc("PUT /api/routes/{name}",
		s.requireAuth(s.requirePermission(rbac.RoutesWrite, s.handleUpdateRoute)))
	s.mux.HandleFunc("DELETE /api/routes/{name}",
		s.requireAuth(s.requirePermission(rbac.RoutesWrite, s.handleDeleteRoute)))

	// Accounts and roles. The handlers check again through the service; this is
	// the first gate, so a refusal does not depend on the service being wired.
	s.mux.HandleFunc("GET /api/users",
		s.requireAuth(s.requirePermission(rbac.UsersView, s.handleListUsers)))
	s.mux.HandleFunc("POST /api/users",
		s.requireAuth(s.requirePermission(rbac.UsersWrite, s.handleCreateUser)))
	s.mux.HandleFunc("PUT /api/users/{id}",
		s.requireAuth(s.requirePermission(rbac.UsersWrite, s.handleUpdateUser)))
	s.mux.HandleFunc("POST /api/users/{id}/password",
		s.requireAuth(s.requirePermission(rbac.UsersWrite, s.handleResetUserPassword)))
	s.mux.HandleFunc("DELETE /api/users/{id}",
		s.requireAuth(s.requirePermission(rbac.UsersWrite, s.handleDeleteUser)))
	s.mux.HandleFunc("GET /api/roles",
		s.requireAuth(s.requirePermission(rbac.UsersView, s.handleListRoles)))
	s.mux.HandleFunc("POST /api/roles",
		s.requireAuth(s.requirePermission(rbac.UsersWrite, s.handleCreateRole)))
	s.mux.HandleFunc("PUT /api/roles/{name}",
		s.requireAuth(s.requirePermission(rbac.UsersWrite, s.handleUpdateRole)))
	s.mux.HandleFunc("DELETE /api/roles/{name}",
		s.requireAuth(s.requirePermission(rbac.UsersWrite, s.handleDeleteRole)))

	// "/api/" is more specific than "/", so unmatched API paths get a JSON 404
	// instead of being swallowed by the SPA fallback.
	s.mux.HandleFunc("/api/", s.handleAPINotFound)
	s.mux.Handle("/", s.spaHandler())
}

func parseTrustedProxies(entries []string) ([]*net.IPNet, error) {
	nets := make([]*net.IPNet, 0, len(entries))
	for _, e := range entries {
		if _, n, err := net.ParseCIDR(e); err == nil {
			nets = append(nets, n)
			continue
		}
		ip := net.ParseIP(e)
		if ip == nil {
			return nil, fmt.Errorf("api: trusted proxy %q is neither an IP nor a CIDR", e)
		}
		bits := 32
		if ip.To4() == nil {
			bits = 128
		}
		nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	return nets, nil
}

// responseRecorder captures the status and size for access logging while
// preserving the optional interfaces handlers may rely on.
type responseRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *responseRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// Flush keeps Server-Sent Events working through the logging wrapper.
func (r *responseRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *responseRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			// net/http uses this sentinel to abort a connection deliberately;
			// re-panicking lets it do so.
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			s.logger.Error("panic while handling request",
				"method", r.Method, "path", r.URL.Path,
				"panic", rec, "stack", string(debug.Stack()))
			writeError(w, s.logger, http.StatusInternalServerError, "internal error")
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := s.now()
		rec := &responseRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)

		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}

		// Static asset requests would otherwise drown the log at info level.
		level := slog.LevelInfo
		switch {
		case strings.HasPrefix(r.URL.Path, "/assets/"):
			level = slog.LevelDebug
		case status >= 500:
			level = slog.LevelError
		case status == http.StatusUnauthorized || status == http.StatusNotFound:
			// Routine. The dashboard probes /api/auth/me before anyone has signed
			// in, so every first visit produces a 401, and a stale tab can request
			// a path that no longer exists. Warning on those buries the 4xx that do
			// signal a problem — the 403 from the CSRF check above all.
			level = slog.LevelInfo
		case status >= 400:
			level = slog.LevelWarn
		}

		s.logger.Log(r.Context(), level, "http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"bytes", rec.bytes,
			"duration_ms", s.now().Sub(start).Milliseconds(),
			"client_ip", s.clientIP(r),
		)
	})
}
