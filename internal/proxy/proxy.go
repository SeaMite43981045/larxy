// Package proxy implements the Minecraft data plane: listeners that accept
// player connections, read the plaintext handshake, choose a backend, and then
// get out of the way.
//
// Everything here is built around one property: after the handshake (and at most
// the login start) the connection is forwarded as opaque bytes. larxy is not a
// Minecraft proxy in the Velocity sense — it never terminates encryption, never
// inspects play traffic, and therefore cannot corrupt a session it does not
// understand.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SeaMite43981045/larxy/internal/access"
	"github.com/SeaMite43981045/larxy/internal/mcproto"
	"github.com/SeaMite43981045/larxy/internal/router"
)

// Errors reported on a finished session. They are descriptive, not fatal.
var (
	// ErrNoRoute means the requested hostname resolved to nothing.
	ErrNoRoute = errors.New("proxy: no route for the requested hostname")
	// ErrNoBackend means the route matched but every instance it names is
	// disabled.
	ErrNoBackend = errors.New("proxy: route has no enabled instance")
	// ErrLegacyPing means a pre-1.7 client performed a server list ping.
	ErrLegacyPing = errors.New("proxy: legacy server list ping")
	// ErrMaintenance marks a connection refused because the chosen instance is in
	// maintenance. It is a configured state, so it is logged as such rather than
	// as a failure.
	ErrMaintenance = errors.New("proxy: instance is in maintenance")
	// ErrRefused marks a connection refused by the player name rules. Like
	// maintenance it is a configured state, so it is not logged as a failure.
	ErrRefused = errors.New("proxy: the player name is not allowed")

	// refusalDrainTimeout bounds how long a refused login is given to close its own
	// side after being told why. It only has to outlast a client reading one packet.
	refusalDrainTimeout = time.Second
)

// Listener is one TCP socket that accepts player connections.
//
// Separate listeners exist because the port is part of how a player reaches a
// server: some deployments give each world its own port, and the port also
// disambiguates connections from clients that send an IP literal rather than the
// hostname they typed.
type Listener struct {
	// Bind is the listen address, e.g. "0.0.0.0:25565".
	Bind string
	// DefaultRoute names the route used when the requested hostname matches
	// nothing. Empty means unmatched connections get no backend.
	DefaultRoute string
}

// Options configures the data plane.
type Options struct {
	// Routes is the current routing table, behind a holder rather than held
	// directly: the panel replaces the table when configuration changes, and the
	// data plane must see the new one for the next connection without a restart.
	Routes *router.Holder
	Logger *slog.Logger

	// HandshakeTimeout bounds how long a client may take to send its handshake.
	HandshakeTimeout time.Duration
	// LoginStartTimeout bounds the wait for the login start frame. It only gates
	// player-name collection, so a slow client loses the name, not the session.
	LoginStartTimeout time.Duration
	// BackendDialTimeout bounds connecting to a backend. It must stay well under
	// the client's own connection timeout (about 30 seconds) or a player sees a
	// generic failure instead of an error message.
	BackendDialTimeout time.Duration
	// StatusExchangeTimeout bounds a status ping the proxy answers itself.
	StatusExchangeTimeout time.Duration

	// StatusVersionName is the version string in responses the proxy generates.
	StatusVersionName string
	// DeniedMOTD is shown to a client a route's own rules refuse.
	//
	// A denied status ping is answered rather than dropped. The hostname exists and
	// the client asked politely; a dead socket would look like a broken proxy and
	// send the operator looking in the wrong place. A denied login is refused with
	// the same text.
	DeniedMOTD string

	// UnmatchedMOTD is shown when a hostname resolves to no route.
	UnmatchedMOTD string
	// BackendDownMOTD is shown when a route exists but no backend answers.
	BackendDownMOTD string
	// AnswerUnmatchedStatus controls whether an unmatched hostname receives a
	// status response. A bare IP literal never does, which keeps the proxy from
	// announcing itself to port scanners.
	AnswerUnmatchedStatus bool

	// Access is the connection policy. A nil policy admits everything, which is the
	// default: every limit it can apply is opt-in.
	Access *access.Policy

	// BackendStatus returns what the health probe last saw of an instance. The zero
	// value means nothing is known.
	//
	// It serves two purposes: it lets larxy answer a server list ping itself — for
	// an instance in maintenance, or one with a MOTD override — with the version and
	// population the player would actually find, and it decides which instances a
	// route prefers.
	BackendStatus func(instance string) BackendStatus

	// OnSession, when set, receives one record per finished connection.
	OnSession func(Session)
}

// BackendStatus is what the health probe last saw of a backend.
//
// The zero value means nothing is known, which is deliberately different from
// knowing the backend is down: an instance that has not been probed yet must not
// be treated as unreachable, or a route would be taken out of service by the
// probe simply not having run.
//
// The figures are up to one probe interval stale, which is a far better answer
// than a fabricated zero: the entry in the client's server list then shows a
// version they can join and a population that is roughly right.
type BackendStatus struct {
	Known       bool
	Healthy     bool
	VersionName string
	Protocol    int32
	Online      int
	Max         int
}

// Result classifies how a connection ended, as a stable value for the log.
//
// It lives here rather than in the caller because this is where the errors are
// defined. A caller would have to re-derive the same mapping from error values,
// and the two would drift apart the first time an error was added.
func (sess Session) Result() string {
	switch {
	case errors.Is(sess.Err, ErrLegacyPing):
		return "legacy_ping"
	case errors.Is(sess.Err, ErrNoRoute):
		return "no_route"
	case errors.Is(sess.Err, ErrNoBackend):
		return "no_backend"
	case errors.Is(sess.Err, ErrMaintenance):
		return "maintenance"
	case errors.Is(sess.Err, ErrRefused):
		return "refused"
	case sess.Err == nil:
		return "ok"
	case isNormalClose(sess.Err):
		return "closed"
	default:
		return "error"
	}
}

// ShouldLog reports whether a session is worth a row in the connection log.
//
// A successful server list ping is deliberately excluded. It is the
// highest-volume event larxy sees — a client with the multiplayer menu open sends
// one a second — and the least informative, so keeping them would fill the whole
// retention window with nothing. A ping that failed to route is kept, because
// that is either a scanner or a client pointed at the wrong hostname, and both are
// worth seeing.
func (sess Session) ShouldLog() bool {
	return !(sess.NextState == mcproto.StateStatus && sess.Err == nil)
}

// Session is one finished player connection as the proxy saw it.
//
// It is the only thing the proxy reports upward. Metrics, logging, webhook
// notifications and the eventual database writer all consume this, which keeps
// connection handling free of any knowledge about where the data goes.
type Session struct {
	// ID is the connection's identity in the live registry. The metric collector
	// uses it to follow one connection's byte totals from interval to interval, so
	// that its final report adds only what has not already been counted.
	ID         string
	ClientAddr string
	// Host is the normalised lookup key; RawHost is exactly what the handshake
	// carried, which is what a confused operator needs to see.
	Host      string
	RawHost   string
	Protocol  int32
	NextState int32
	Route     string
	// Instance is the name of the backend that served the connection, and
	// Backend its address. The name is what the panel groups by; the address is
	// what an operator needs when something is wrong.
	Instance string
	Backend  string
	// PlayerName is only known for logins, and only when the client chose to
	// send it in time.
	PlayerName string
	BytesUp    int64
	BytesDown  int64
	StartedAt  time.Time
	EndedAt    time.Time
	// Err is non-nil when the session ended for a reason worth reporting.
	Err error
}

// Duration is how long the session lasted.
func (s Session) Duration() time.Duration {
	if s.EndedAt.IsZero() {
		return 0
	}
	return s.EndedAt.Sub(s.StartedAt)
}

// Server is the data plane.
type Server struct {
	opts      Options
	listeners []Listener

	// registry tracks in-flight connections for the panel. It is internal
	// because connection handling should not care who consumes the data.
	registry *Registry

	mu     sync.Mutex
	opened []net.Listener
	addrs  []string
	active atomic.Int64
}

// New validates options and builds the data plane. Listeners are not bound until
// Start, so a configuration error surfaces without leaving sockets behind.
func New(opts Options, listeners []Listener) (*Server, error) {
	if opts.Logger == nil {
		return nil, fmt.Errorf("proxy: Logger is required")
	}
	if opts.Routes == nil {
		return nil, fmt.Errorf("proxy: Routes is required")
	}
	if len(listeners) == 0 {
		return nil, fmt.Errorf("proxy: at least one listener is required")
	}

	for i, ln := range listeners {
		if _, _, err := net.SplitHostPort(ln.Bind); err != nil {
			return nil, fmt.Errorf("proxy: listener %d bind %q is not host:port: %w", i+1, ln.Bind, err)
		}
		if ln.DefaultRoute != "" {
			if _, ok := opts.Routes.Get().ByName(ln.DefaultRoute); !ok {
				return nil, fmt.Errorf("proxy: listener %s default_route %q is not a configured route",
					ln.Bind, ln.DefaultRoute)
			}
		}
	}

	// Defaults are chosen to stay comfortably inside the Minecraft client's own
	// roughly-30-second connection timeout.
	if opts.HandshakeTimeout <= 0 {
		opts.HandshakeTimeout = 5 * time.Second
	}
	if opts.LoginStartTimeout <= 0 {
		opts.LoginStartTimeout = 5 * time.Second
	}
	if opts.BackendDialTimeout <= 0 {
		opts.BackendDialTimeout = 3 * time.Second
	}
	if opts.StatusExchangeTimeout <= 0 {
		opts.StatusExchangeTimeout = 3 * time.Second
	}
	if opts.StatusVersionName == "" {
		opts.StatusVersionName = "larxy"
	}

	return &Server{opts: opts, listeners: listeners, registry: NewRegistry()}, nil
}

// Sessions returns a snapshot of the in-flight connections, oldest first.
func (s *Server) Sessions() []LiveConn { return s.registry.Snapshot(time.Now()) }

// Totals returns the aggregate figures across in-flight connections.
func (s *Server) Totals() Totals { return s.registry.Totals() }

// ActiveConnections reports how many connections are being handled.
func (s *Server) ActiveConnections() int64 { return s.active.Load() }

// Addrs returns the addresses the listeners actually bound to, in configuration
// order. It stays empty until Start has bound them, which matters for a listener
// on port 0 and for reporting the real address rather than the requested one.
func (s *Server) Addrs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.addrs...)
}

// denyRoute answers a client the route's rules refuse.
//
// A status ping gets a status response rather than a closed socket, so the entry
// stays in the client's server list with a message that explains itself. A login
// gets the same text as a login disconnect, which is the only place a client is
// shown a reason before it is in the world.
func (s *Server) denyRoute(conn net.Conn, fr *mcproto.FrameReader, hs mcproto.Handshake) {
	if hs.WantsStatus() {
		// No instance was chosen and none will be, so there is no backend status to
		// report and the response falls back to larxy's own version.
		s.serveOwnStatus(conn, fr, hs, s.opts.DeniedMOTD, nil)
		return
	}
	s.refuseLogin(conn, hs, s.opts.DeniedMOTD)
}

// admit consults the access policy, if one is configured.
func (s *Server) admit(addr netip.Addr) access.Decision {
	if s.opts.Access == nil {
		return access.Decision{Allowed: true}
	}
	return s.opts.Access.Allow(addr)
}

// admitName applies the player name rules, if any are configured.
func (s *Server) admitName(name string) access.Decision {
	if s.opts.Access == nil {
		return access.Decision{Allowed: true}
	}
	return s.opts.Access.AllowName(name)
}

// release balances admit for a connection that has ended.
func (s *Server) release(conn net.Conn) {
	if s.opts.Access == nil {
		return
	}
	if addr, ok := remoteAddr(conn); ok {
		s.opts.Access.Release(addr)
	}
}

// remoteAddr extracts the peer address.
//
// It goes through netip so that an IPv4 address arriving in its IPv4-in-IPv6 form
// is unmapped once, here, rather than every rule having to remember.
func remoteAddr(conn net.Conn) (netip.Addr, bool) {
	if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		if addr, ok := netip.AddrFromSlice(tcp.IP); ok {
			return addr.Unmap(), true
		}
	}
	addrPort, err := netip.ParseAddrPort(conn.RemoteAddr().String())
	if err != nil {
		return netip.Addr{}, false
	}
	return addrPort.Addr().Unmap(), true
}

// Start binds every listener and serves until the context is cancelled.
//
// Cancellation closes the listeners immediately and then waits for in-flight
// sessions to finish, so an upgrade does not cut players off mid-game.
func (s *Server) Start(ctx context.Context) error {
	var wg sync.WaitGroup

	for _, ln := range s.listeners {
		tcpListener, err := net.Listen("tcp", ln.Bind)
		if err != nil {
			// Roll back whatever bound successfully, so a partial failure does not
			// leave sockets held.
			s.mu.Lock()
			for _, opened := range s.opened {
				opened.Close()
			}
			s.opened, s.addrs = nil, nil
			s.mu.Unlock()
			return fmt.Errorf("proxy: listen on %s: %w", ln.Bind, err)
		}

		s.mu.Lock()
		s.opened = append(s.opened, tcpListener)
		s.addrs = append(s.addrs, tcpListener.Addr().String())
		s.mu.Unlock()

		s.opts.Logger.Info("minecraft listener started",
			"address", tcpListener.Addr().String(),
			"default_route", ln.DefaultRoute,
		)

		wg.Add(1)
		go func(ln Listener, l net.Listener) {
			defer wg.Done()
			s.acceptLoop(ctx, l, ln)
		}(ln, tcpListener)
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		_ = s.Close()
	}()

	wg.Wait()
	<-stopped
	return nil
}

// Close stops accepting new connections. In-flight sessions are left alone, so a
// shutdown drains rather than drops.
func (s *Server) Close() error {
	s.mu.Lock()
	opened := s.opened
	s.mu.Unlock()

	var err error
	for _, l := range opened {
		if cerr := l.Close(); cerr != nil && !errors.Is(cerr, net.ErrClosed) && err == nil {
			err = cerr
		}
	}
	return err
}

func (s *Server) acceptLoop(ctx context.Context, l net.Listener, cfg Listener) {
	var wg sync.WaitGroup
	// Draining in-flight sessions here means a shutdown waits for players rather
	// than cutting them off.
	defer wg.Wait()

	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			// A transient accept failure (file descriptor exhaustion, for
			// instance) must not kill the listener.
			s.opts.Logger.Warn("accept failed", "address", cfg.Bind, "error", err)
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}

		// The policy is applied before anything is read, and a refusal closes the
		// connection immediately. Delaying an accept would let a flood set the pace for
		// everyone behind it, which is the behaviour this replaces.
		if addr, ok := remoteAddr(conn); ok {
			if decision := s.admit(addr); !decision.Allowed {
				s.opts.Logger.Debug("connection refused",
					"client_ip", addr.String(), "listener", cfg.Bind, "reason", decision.Reason)
				conn.Close()
				continue
			}
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer s.release(conn)
			s.handle(ctx, conn, cfg)
		}()
	}
}

func (s *Server) handle(ctx context.Context, conn net.Conn, ln Listener) {
	s.active.Add(1)
	defer s.active.Add(-1)

	sess := Session{
		ClientAddr: clientIP(conn),
		StartedAt:  time.Now(),
	}

	// tracked is set once the handshake has been decoded: only then is there
	// anything worth reporting, since a connection that never gets that far has
	// no host, no protocol and no route.
	var tracked *Tracked

	defer func() {
		conn.Close()
		sess.EndedAt = time.Now()
		tracked.Release()
		s.logSession(sess)
		if s.opts.OnSession != nil {
			s.opts.OnSession(sess)
		}
	}()

	// Bound the plaintext phase; a client that connects and says nothing must not
	// hold a file descriptor forever. The deadline is lifted before proxying,
	// because a play session legitimately lasts hours.
	if err := conn.SetReadDeadline(time.Now().Add(s.opts.HandshakeTimeout)); err != nil {
		sess.Err = fmt.Errorf("set handshake deadline: %w", err)
		return
	}

	fr := mcproto.NewFrameReader(conn)

	firstByte, err := fr.Buffered().Peek(1)
	if err != nil {
		sess.Err = fmt.Errorf("read first byte: %w", err)
		return
	}

	if mcproto.IsLegacyPing(firstByte[0]) {
		// A pre-1.7 client cannot join; answer with the kick packet that tells it
		// so. Modern clients send this too when a server looks dead, so it is a
		// diagnostic rather than an attack signature.
		_, _ = conn.Write(mcproto.LegacyKickResponse(s.opts.StatusVersionName, s.opts.UnmatchedMOTD, 0, 0))
		sess.Err = ErrLegacyPing
		return
	}

	handshakeFrame, err := fr.ReadFrame()
	if err != nil {
		sess.Err = fmt.Errorf("read handshake: %w", err)
		return
	}

	hs, err := mcproto.DecodeHandshake(handshakeFrame)
	if err != nil {
		sess.Err = err
		return
	}

	sess.RawHost = hs.ServerAddress
	sess.Host = router.NormaliseHost(hs.ServerAddress)
	sess.Protocol = hs.ProtocolVersion
	sess.NextState = hs.NextState

	tracked = s.registry.Track(sess.ClientAddr, sess.Host, sess.RawHost, hs.ProtocolVersion, hs.NextState)
	sess.ID = tracked.ID()

	// One snapshot per connection: the table is read once so that matching and
	// selection cannot disagree, even if a change lands mid-handshake.
	table := s.opts.Routes.Get()

	route, ok := table.Match(sess.Host)
	if !ok && ln.DefaultRoute != "" {
		route, ok = table.ByName(ln.DefaultRoute)
	}
	if !ok {
		sess.Err = ErrNoRoute
		s.opts.Logger.Info("no route for requested host",
			"host", sess.Host,
			"raw_host", sess.RawHost,
			"client_ip", sess.ClientAddr,
			"protocol", hs.ProtocolVersion,
			"listener", ln.Bind,
		)
		// A named address that matches nothing is nearly always a typo by a real
		// player, so it gets a readable answer. A bare IP is what a scanner sends,
		// so it gets silence.
		if hs.WantsStatus() && s.opts.AnswerUnmatchedStatus && !router.IsIPLiteral(sess.Host) {
			// No route matched, so there is no instance whose status could be shown.
			s.serveOwnStatus(conn, fr, hs, s.opts.UnmatchedMOTD, nil)
		}
		return
	}
	sess.Route = route.Name

	// The route's own rules are checked before an instance is chosen, so a refused
	// client cannot even learn which backend would have served it.
	//
	// The address here is the socket peer, which is the client: larxy only ever sends
	// PROXY protocol headers, never accepts them, so there is no forwarded address
	// that could disagree with it.
	if clientAddr, ok := remoteAddr(conn); ok {
		if decision := route.AllowsAddress(clientAddr); !decision.Allowed {
			sess.Err = ErrRefused
			reason := "route " + route.Name + ": " + decision.Reason
			s.opts.Logger.Info("connection refused by the route's rules",
				"route", route.Name, "client_ip", sess.ClientAddr, "host", sess.Host,
				"reason", reason)
			s.denyRoute(conn, fr, hs)
			return
		}
	}

	// Prefer an instance the probe last found reachable. If none is, fall back to
	// any serving instance rather than refusing to route: a false negative from the
	// probe must not take a working route down, and a route whose backends are all
	// reported unhealthy is still better served by trying one than by turning players
	// away.
	instance, ok := table.PickHealthy(route, func(in *router.Instance) bool {
		return s.reachable(in.Name)
	})
	if !ok {
		instance, ok = table.Pick(route)
	}
	if !ok {
		// Every instance of the route is disabled, which is a configuration
		// state rather than a fault: report it the same way as an unreachable
		// backend so an operator sees a message instead of a hang.
		sess.Err = ErrNoBackend
		s.opts.Logger.Warn("route has no enabled instance", "route", route.Name)
		if hs.WantsStatus() {
			// No instance was chosen, so there is no backend status to report.
			s.serveOwnStatus(conn, fr, hs, s.opts.BackendDownMOTD, nil)
		}
		return
	}
	sess.Instance = instance.Name
	sess.Backend = instance.Address
	tracked.SetRoute(route.Name, instance.Name, instance.Address)

	// Maintenance is decided before the backend is touched, because the point of
	// the mode is that the backend is not taking players: the entry stays in the
	// server list with the maintenance message, and a login is refused with it.
	//
	// enabled and maintenance are deliberately different switches. enabled takes an
	// instance out of rotation; maintenance leaves it in rotation and refuses, so a
	// single-instance route stays visible while it is being worked on.
	if instance.Maintenance {
		sess.Err = ErrMaintenance
		s.opts.Logger.Info("connection refused: instance in maintenance",
			"route", route.Name, "instance", instance.Name, "client_ip", sess.ClientAddr)
		switch {
		case hs.WantsStatus():
			s.serveOwnStatus(conn, fr, hs, instance.MaintenanceMOTD, s.backendStatus(instance.Name))
		case hs.WantsLogin():
			s.refuseLogin(conn, hs, instance.MaintenanceMOTD)
		}
		return
	}

	// A MOTD override is served the same way, so the configured text appears
	// together with the backend's real version and population. Logins are
	// untouched: only what the server list shows changes.
	if instance.MOTDOverride != "" && hs.WantsStatus() {
		s.serveOwnStatus(conn, fr, hs, instance.MOTDOverride, s.backendStatus(instance.Name))
		return
	}

	// The login start is read before the backend is dialled whenever something
	// depends on the player's name. BungeeCord forwarding needs it to build the
	// handshake's forwarding fields; the name rules need it to decide whether to
	// connect at all. Deciding either after the backend had been told who is
	// joining would be too late to matter.
	//
	// Only for a login. A status ping has no name and is forwarded with its
	// handshake untouched, which is also what BungeeCord does.
	var (
		loginStart     []byte
		loginForwarded bool
	)
	needsName := instance.Forwarding == router.ForwardBungeeLegacy ||
		(s.opts.Access != nil && s.opts.Access.HasNameRules()) ||
		route.HasNameRules()
	if needsName && hs.WantsLogin() {
		raw, readErr := s.readLoginStart(conn, fr, &sess, tracked)
		if readErr != nil {
			// Without the name there is no way to tell whether this player is
			// allowed, and carrying on would let a client past the rules by sending a
			// login start that does not parse. Refusing is the only safe answer.
			sess.Err = readErr
			return
		}
		loginStart = raw
		loginForwarded = true

		// The global name rules and the route's own both have to admit the player,
		// for the same reason the address rules do: the route layer narrows.
		if decision := s.admitName(sess.PlayerName); !decision.Allowed {
			sess.Err = ErrRefused
			s.opts.Logger.Info("connection refused",
				"client_ip", sess.ClientAddr, "host", sess.Host,
				"player", sess.PlayerName, "reason", decision.Reason)
			s.refuseLogin(conn, hs, s.opts.Access.DenyMessage())
			return
		}
		if decision := route.AllowsName(sess.PlayerName); !decision.Allowed {
			sess.Err = ErrRefused
			reason := "route " + route.Name + ": " + decision.Reason
			s.opts.Logger.Info("connection refused by the route's rules",
				"route", route.Name, "client_ip", sess.ClientAddr, "host", sess.Host,
				"player", sess.PlayerName, "reason", reason)
			s.refuseLogin(conn, hs, s.opts.DeniedMOTD)
			return
		}
	}

	dialCtx, cancel := context.WithTimeout(ctx, s.opts.BackendDialTimeout)
	defer cancel()

	var dialer net.Dialer
	upstream, err := dialer.DialContext(dialCtx, "tcp", instance.Address)
	if err != nil {
		sess.Err = fmt.Errorf("dial instance %s at %s: %w", instance.Name, instance.Address, err)
		s.opts.Logger.Warn("instance unreachable",
			"route", route.Name, "instance", instance.Name, "address", instance.Address, "error", err)
		if hs.WantsStatus() {
			s.serveOwnStatus(conn, fr, hs, s.opts.BackendDownMOTD, s.backendStatus(instance.Name))
		}
		return
	}
	defer upstream.Close()

	// PROXY protocol v2, when the instance asks for it, goes before everything
	// else on the connection. The backend reads it before any Minecraft framing,
	// and with proxy-protocol enabled it drops a connection that omits it — which
	// is why this cannot be sent later or made conditional on the intent.
	if instance.Forwarding == router.ForwardProxyV2 {
		header, err := mcproto.EncodeProxyV2Header(conn.RemoteAddr(), conn.LocalAddr())
		if err != nil {
			sess.Err = fmt.Errorf("build PROXY protocol header: %w", err)
			return
		}
		if _, err := writeAll(tracked.UpWriter(upstream), header); err != nil {
			sess.Err = fmt.Errorf("send PROXY protocol header: %w", err)
			return
		}
	}

	// The handshake is forwarded exactly as it arrived, except when the instance
	// asks for BungeeCord-style forwarding, which by definition puts the client
	// address and the player's identity into the handshake's address field.
	//
	// Re-encoding drops anything larxy does not model — Forge's "\0FML3\0" token,
	// for example — so it is done only where forwarding requires it.
	//
	// The UUID is the offline-mode one: larxy never terminates encryption, so it
	// cannot know the account's real UUID. The backend this mode requires runs
	// online-mode=false and would derive the same offline UUID for itself, so
	// identity is unchanged by forwarding it; what forwarding gains is the
	// client address.
	handshakeOut := handshakeFrame.Raw
	if instance.Forwarding == router.ForwardBungeeLegacy && loginForwarded {
		handshakeOut = mcproto.EncodeBungeeHandshake(
			hs.ProtocolVersion, hs.ServerAddress, hs.ServerPort, hs.NextState,
			sess.ClientAddr, mcproto.OfflineUUID(sess.PlayerName), "[]")
	}
	if _, err := writeAll(tracked.UpWriter(upstream), handshakeOut); err != nil {
		sess.Err = fmt.Errorf("forward handshake: %w", err)
		return
	}

	if loginForwarded {
		if _, err := writeAll(tracked.UpWriter(upstream), loginStart); err != nil {
			sess.Err = fmt.Errorf("forward login start: %w", err)
			return
		}
	}

	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		sess.Err = fmt.Errorf("clear handshake deadline: %w", err)
		return
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// Errors here are the ordinary end of a session (EOF, reset), so they are
		// recorded rather than logged as failures.
		n, err := io.Copy(tracked.DownWriter(conn), upstream)
		sess.BytesDown = n
		if err != nil && sess.Err == nil {
			sess.Err = err
		}
		halfCloseWrite(conn)
	}()

	sess.BytesUp = s.pumpClient(upstream, conn, fr, hs, &sess, tracked, loginForwarded)
	halfCloseWrite(upstream)

	wg.Wait()
}

// pumpClient forwards the client's byte stream to the backend.
//
// For a login it first consumes the login start frame to learn the player's
// name, forwarding that frame verbatim as it goes. If the frame does not arrive
// intact, whatever was already consumed is forwarded before falling back to a
// plain copy — nothing is dropped and nothing is sent twice, because the copy
// resumes from the buffered reader that owns those bytes rather than from the
// socket.
func (s *Server) pumpClient(backend net.Conn, client net.Conn, fr *mcproto.FrameReader, hs mcproto.Handshake, sess *Session, tracked *Tracked, loginAlreadyForwarded bool) int64 {
	var written int64

	if hs.WantsLogin() && !loginAlreadyForwarded {
		if err := client.SetReadDeadline(time.Now().Add(s.opts.LoginStartTimeout)); err != nil {
			sess.Err = fmt.Errorf("set login-start deadline: %w", err)
			return written
		}

		frame, err := fr.ReadFrame()
		switch {
		case err == nil:
			if name, decErr := mcproto.DecodeLoginStart(frame); decErr == nil {
				sess.PlayerName = name
				tracked.SetPlayer(name)
			} else {
				// The stream is still perfectly forwardable; we simply do not
				// learn the name. Worth a debug line, not an error.
				s.opts.Logger.Debug("second client frame is not a login start",
					"client_ip", sess.ClientAddr, "packet_id", frame.PacketID, "error", decErr)
			}
			n, wErr := writeAll(tracked.UpWriter(backend), frame.Raw)
			written += n
			if wErr != nil {
				sess.Err = fmt.Errorf("forward login start: %w", wErr)
				return written
			}
		default:
			if pending := fr.Pending(); len(pending) > 0 {
				n, _ := writeAll(tracked.UpWriter(backend), pending)
				written += n
			}
			s.opts.Logger.Debug("login start not received",
				"client_ip", sess.ClientAddr, "error", err)
		}

		// Lift the deadline before the long-lived copy.
		if err := client.SetReadDeadline(time.Time{}); err != nil {
			sess.Err = fmt.Errorf("clear login-start deadline: %w", err)
			return written
		}
	} else if loginAlreadyForwarded {
		// The login start was read earlier, but its deadline is still set on the
		// connection and would kill the play session.
		if err := client.SetReadDeadline(time.Time{}); err != nil {
			sess.Err = fmt.Errorf("clear login-start deadline: %w", err)
			return written
		}
	}

	n, err := io.Copy(tracked.UpWriter(backend), fr.Buffered())
	written += n
	if err != nil && sess.Err == nil {
		sess.Err = err
	}
	return written
}

// backendStatus returns the backend's last known status, or nil when nothing is
// known or the backend was last found unreachable.
//
// An unreachable backend returns nil as well: showing a stale version for a server
// that is not answering would be worse than showing nothing.
func (s *Server) backendStatus(instance string) *BackendStatus {
	if s.opts.BackendStatus == nil {
		return nil
	}
	status := s.opts.BackendStatus(instance)
	if !status.Known || !status.Healthy {
		return nil
	}
	return &status
}

// reachable reports whether an instance should be preferred for a new connection.
//
// An instance that has not been probed counts as reachable. The alternative —
// treating unknown as down — would take every route out of service during the
// first probe interval after a start, which is exactly when players are arriving.
func (s *Server) reachable(instance string) bool {
	if s.opts.BackendStatus == nil {
		return true
	}
	status := s.opts.BackendStatus(instance)
	return !status.Known || status.Healthy
}

// refuseLogin tells a client why it is not being let in.
//
// The packet shape changed in 1.20.3, so the encoder picks the form from the
// protocol number; sending the wrong one leaves the player with a generic
// protocol error instead of the reason.
func (s *Server) refuseLogin(conn net.Conn, hs mcproto.Handshake, reason string) {
	if err := conn.SetWriteDeadline(time.Now().Add(s.opts.StatusExchangeTimeout)); err != nil {
		return
	}
	defer conn.SetWriteDeadline(time.Time{})

	if _, err := conn.Write(mcproto.EncodeLoginDisconnect(reason)); err != nil {
		s.opts.Logger.Debug("could not send the refusal", "error", err)
	}

	// Then close the conversation down carefully, which matters more than it looks.
	//
	// The client's login start is still sitting unread in the receive buffer — this
	// path never consumed it — and closing a socket with unread data in that buffer
	// makes the stack send RST rather than FIN. The reset can reach the client
	// before it has processed the refusal, so the player sees "connection reset"
	// instead of the reason. Found by dumping the bytes: the packet was correct and
	// the client still reported a reset.
	//
	// Half-closing sends the FIN the client expects, and reading until it closes its
	// own side (or the drain window expires) leaves nothing for the reset to be
	// triggered by.
	halfCloseWrite(conn)
	if err := conn.SetReadDeadline(time.Now().Add(refusalDrainTimeout)); err != nil {
		return
	}
	buf := make([]byte, 512)
	for {
		if _, err := conn.Read(buf); err != nil {
			return
		}
	}
}

// readLoginStart consumes the login start frame, records the player's name, and
// returns the frame's bytes so the caller can forward them once the backend is
// up.
//
// Unlike the tolerant path in pumpClient, a failure here is fatal to the caller:
// the bytes it consumed cannot be replayed from the socket, and BungeeCord
// forwarding cannot be built without the name. A client that does not send a
// login start is not joining anyway.
func (s *Server) readLoginStart(client net.Conn, fr *mcproto.FrameReader, sess *Session, tracked *Tracked) ([]byte, error) {
	if err := client.SetReadDeadline(time.Now().Add(s.opts.LoginStartTimeout)); err != nil {
		return nil, fmt.Errorf("set login-start deadline: %w", err)
	}

	frame, err := fr.ReadFrame()
	if err != nil {
		return nil, fmt.Errorf("read login start: %w", err)
	}
	name, err := mcproto.DecodeLoginStart(frame)
	if err != nil {
		return nil, fmt.Errorf("login start: %w", err)
	}

	sess.PlayerName = name
	tracked.SetPlayer(name)
	return frame.Raw, nil
}

// serveOwnStatus answers a server list ping entirely inside the proxy.
//
// The client's frames are read from the same FrameReader that consumed the
// handshake, so a status request that arrived in the same TCP segment as the
// handshake is still seen. Creating a fresh reader over the socket here — the
// mistake that made mc-router's fallback wait for a timeout and then never send
// its pong — would lose exactly those bytes.
func (s *Server) serveOwnStatus(conn net.Conn, fr *mcproto.FrameReader, hs mcproto.Handshake, description string, backend *BackendStatus) {
	if err := conn.SetReadDeadline(time.Now().Add(s.opts.StatusExchangeTimeout)); err != nil {
		return
	}
	defer conn.SetReadDeadline(time.Time{})

	responded := false
	for {
		frame, err := fr.ReadFrame()
		if err != nil {
			return
		}

		switch frame.PacketID {
		case mcproto.PacketIDStatusRequest:
			if responded {
				continue
			}
			if !s.writeStatus(conn, hs, description, backend) {
				return
			}
			responded = true

		case mcproto.PacketIDPing:
			payload, err := mcproto.DecodePingPayload(frame)
			if err != nil {
				return
			}
			// A client may skip the status request entirely and ping first.
			if !responded {
				if !s.writeStatus(conn, hs, description, backend) {
					return
				}
				responded = true
			}
			// The payload must be echoed byte for byte; the client times the
			// round trip from it.
			if _, err := conn.Write(mcproto.EncodePong(payload)); err != nil {
				return
			}
			return

		default:
			// Anything else in the status state means we do not understand this
			// client. Stop rather than guess.
			s.opts.Logger.Debug("unexpected packet during status exchange",
				"packet_id", frame.PacketID, "host", hs.ServerAddress)
			return
		}
	}
}

func (s *Server) writeStatus(conn net.Conn, hs mcproto.Handshake, description string, backend *BackendStatus) bool {
	version := mcproto.StatusVersion{Name: s.opts.StatusVersionName, Protocol: hs.ProtocolVersion}
	var players *mcproto.StatusPlayers
	if backend != nil {
		if backend.VersionName != "" {
			version.Name = backend.VersionName
		}
		if backend.Protocol != 0 {
			version.Protocol = backend.Protocol
		}
		players = &mcproto.StatusPlayers{Online: backend.Online, Max: backend.Max}
	} else {
		// The client's own protocol number is echoed back when the backend's is
		// unknown. Replying with a fixed value makes the client mark the entry as
		// version-incompatible and hide the message entirely.
		version.Protocol = hs.ProtocolVersion
	}

	out, err := mcproto.EncodeStatusResponse(mcproto.StatusResponse{
		Version:     version,
		Players:     players,
		Description: mcproto.TextDescription(description),
	})
	if err != nil {
		s.opts.Logger.Error("encode status response failed", "error", err)
		return false
	}
	if _, err := conn.Write(out); err != nil {
		return false
	}
	return true
}

func (s *Server) logSession(sess Session) {
	attrs := []any{
		"client_ip", sess.ClientAddr,
		"host", sess.Host,
		// The literal handshake address matters when a player reports that a
		// server "does not exist": modded clients append their own tokens to it,
		// and seeing the raw value is what makes that diagnosable.
		"raw_host", sess.RawHost,
		"protocol", sess.Protocol,
		"next_state", sess.NextState,
		"route", sess.Route,
		"instance", sess.Instance,
		"backend", sess.Backend,
		"player", sess.PlayerName,
		"bytes_up", sess.BytesUp,
		"bytes_down", sess.BytesDown,
		"duration_ms", sess.Duration().Milliseconds(),
	}

	// A plain disconnect is normal traffic and would drown the log at info level.
	switch {
	case isNormalClose(sess.Err):
		s.opts.Logger.Info("session closed", attrs...)
	case errors.Is(sess.Err, ErrNoRoute):
		// Already logged with full detail where it was detected.
		s.opts.Logger.Debug("session closed without a route", attrs...)
	case errors.Is(sess.Err, ErrMaintenance):
		// A configured state, already logged where it was decided.
		s.opts.Logger.Debug("session refused for maintenance", attrs...)
	case errors.Is(sess.Err, ErrRefused):
		s.opts.Logger.Debug("session refused by the name rules", attrs...)
	default:
		attrs = append(attrs, "error", sess.Err)
		s.opts.Logger.Warn("session ended with an error", attrs...)
	}
}
