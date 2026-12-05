// Command larxy is a Minecraft Java Edition reverse proxy: one port in front of
// many backends, selected by the hostname the player typed, plus an embedded
// web panel for configuration and monitoring.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SeaMite43981045/larxy/internal/access"
	"github.com/SeaMite43981045/larxy/internal/accountsvc"
	"github.com/SeaMite43981045/larxy/internal/api"
	"github.com/SeaMite43981045/larxy/internal/auth"
	"github.com/SeaMite43981045/larxy/internal/config"
	"github.com/SeaMite43981045/larxy/internal/configsvc"
	"github.com/SeaMite43981045/larxy/internal/health"
	"github.com/SeaMite43981045/larxy/internal/metrics"
	"github.com/SeaMite43981045/larxy/internal/proxy"
	"github.com/SeaMite43981045/larxy/internal/router"
	"github.com/SeaMite43981045/larxy/internal/store"
)

// Overridden at build time by scripts/build.sh and scripts/build.ps1, which derive
// both values from the repository instead of asking the builder to type them:
//
//	version = git describe --tags --always --dirty
//	commit  = git rev-parse --short HEAD
//
// "dev" and "none" are the honest labels for a binary built without that metadata
// (a plain `go build`, or a checkout with no git history), so they are never replaced
// with a guess.
var (
	version = "dev"
	commit  = "none"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "larxy:", err)
		os.Exit(1)
	}
}

func run() error {
	fs := flag.NewFlagSet("larxy", flag.ContinueOnError)
	var (
		configPath  = fs.String("config", "", "path to a JSON configuration file")
		bind        = fs.String("bind", "", "panel listen address, host:port (overrides config and LARXY_PANEL_BIND)")
		dbPath      = fs.String("db", "", "SQLite database path (overrides config and LARXY_DB_PATH)")
		logLevel    = fs.String("log-level", "", "log level: debug, info, warn, error")
		showVersion = fs.Bool("version", false, "print the version and exit")
	)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "larxy %s (%s)\n\nUsage:\n  larxy [flags]\n\nFlags:\n", version, commit)
		fs.PrintDefaults()
		fmt.Fprintf(fs.Output(), "\nEnvironment:\n"+
			"  LARXY_PANEL_BIND       panel listen address\n"+
			"  LARXY_DB_PATH          SQLite database path\n"+
			"  LARXY_LOG_LEVEL        debug, info, warn, error\n"+
			"  LARXY_TRUSTED_PROXIES  comma-separated CIDRs allowed to set X-Forwarded-*\n"+
			"  LARXY_PUBLIC_URLS      comma-separated extra browser origins accepted by the CSRF check\n"+
			"  LARXY_ADMIN_USERNAME   administrator name for the first run (default admin)\n"+
			"  LARXY_ADMIN_PASSWORD   administrator password for the first run; omit to have one generated\n")
	}
	if err := fs.Parse(os.Args[1:]); err != nil {
		return err
	}
	if *showVersion {
		fmt.Printf("larxy %s (%s)\n", version, commit)
		return nil
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	// Command-line flags win over the file and the environment.
	if *bind != "" {
		cfg.Panel.Bind = *bind
	}
	if *dbPath != "" {
		cfg.Database.Path = *dbPath
	}
	if *logLevel != "" {
		cfg.Log.Level = *logLevel
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.SlogLevel()}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer st.Close()
	logger.Info("database ready", "path", st.Path())

	if err := bootstrapAdmin(ctx, st, logger); err != nil {
		return err
	}

	// Configuration lives in the database, because the panel edits it at runtime.
	// The configuration file is now only a seed for a fresh database: once the
	// panel has been used, re-applying the file would silently undo edits.
	//
	// An empty table is published before the first load so that the data plane can
	// start in parallel; the real table replaces it moments later.
	emptyTable, err := router.NewTable(nil, nil)
	if err != nil {
		return err
	}
	holder := router.NewHolder(emptyTable)
	configService := configsvc.New(st, holder, logger)

	seedInstances, seedRoutes := configsvc.FromConfig(cfg.Proxy.Instances, cfg.Proxy.Routes)
	seeded, err := configService.SeedFromFile(ctx, seedInstances, seedRoutes)
	if err != nil {
		return err
	}
	if seeded {
		logger.Info("seeded configuration from the config file",
			"instances", len(seedInstances), "routes", len(seedRoutes))
	}
	if err := configService.Reload(ctx); err != nil {
		// A database that holds an invalid configuration is worth failing on: it
		// means something bypassed the validation that writes are supposed to go
		// through, and starting anyway would route players unpredictably.
		return fmt.Errorf("load configuration: %w", err)
	}

	// The health checker probes every instance on an interval and reads the routing
	// table through a function, so a configuration change is picked up without
	// restarting it.
	//
	// It is created before the data plane because the data plane reads its results:
	// a server list ping answered by larxy — for an instance in maintenance, or one
	// with a MOTD override — shows the version and population the probe last saw,
	// rather than inventing them.
	checker := health.New(health.Options{
		Instances: func() []*router.Instance { return configService.Table().Instances() },
		Logger:    logger,
	})
	go checker.Run(ctx)

	listeners := make([]proxy.Listener, 0, len(cfg.Proxy.Listeners))
	for _, l := range cfg.Proxy.Listeners {
		listeners = append(listeners, proxy.Listener{Bind: l.Bind, DefaultRoute: l.DefaultRoute})
	}

	// The connection policy. Built before the data plane so that a configuration it
	// cannot honour stops the process rather than being discovered per connection.
	// The metric collector accumulates between samples. It is filled from the same
	// finished-session hook as the log, plus a periodic snapshot of what is still
	// connected.
	collector := metrics.New()

	accessPolicy, err := access.New(access.Options{
		Allow:               cfg.Proxy.Access.Allow,
		Deny:                cfg.Proxy.Access.Deny,
		PerSecond:           cfg.Proxy.Access.PerSecond,
		Burst:               cfg.Proxy.Access.Burst,
		GlobalPerSecond:     cfg.Proxy.Access.GlobalPerSecond,
		GlobalBurst:         cfg.Proxy.Access.GlobalBurst,
		MaxConnections:      cfg.Proxy.Access.MaxConnections,
		MaxConnectionsPerIP: cfg.Proxy.Access.MaxConnectionsPerIP,
		BanAfterStrikes:     cfg.Proxy.Access.BanAfterStrikes,
		BanMinutes:          cfg.Proxy.Access.BanMinutes,
		AllowNames:          cfg.Proxy.Access.Players.Allow,
		DenyNames:           cfg.Proxy.Access.Players.Deny,
		DenyMessage:         cfg.Proxy.Access.Players.Message,
	}, nil)
	if err != nil {
		return err
	}

	// A refusal needs a reason the player can read. Falling back to a built-in keeps
	// an unconfigured proxy from answering with an empty message, which a client
	// shows as a protocol error rather than as an explanation.
	deniedMOTD := strings.TrimSpace(cfg.Proxy.DeniedMOTD)
	if deniedMOTD == "" {
		deniedMOTD = access.DefaultDenyMessage()
	}

	timeouts := cfg.DataPlaneTimeouts()
	dataPlane, err := proxy.New(proxy.Options{
		Routes:                holder,
		Logger:                logger,
		HandshakeTimeout:      timeouts.Handshake,
		LoginStartTimeout:     timeouts.LoginStart,
		BackendDialTimeout:    timeouts.BackendDial,
		StatusExchangeTimeout: timeouts.StatusExchange,
		StatusVersionName:     cfg.Proxy.StatusVersionName,
		UnmatchedMOTD:         cfg.Proxy.UnmatchedMOTD,
		DeniedMOTD:            deniedMOTD,
		BackendDownMOTD:       cfg.Proxy.BackendDownMOTD,
		AnswerUnmatchedStatus: cfg.Proxy.AnswerUnmatchedStatus,
		Access:                accessPolicy,
		// Finished connections are written to the log here. The proxy reports every
		// one and leaves the decision of what is worth keeping to ShouldLog, which is
		// where the knowledge of the outcomes lives.
		OnSession: func(sess proxy.Session) {
			// The metrics side of the event comes first, and unconditionally. A status
			// ping is counted as a ping rather than a connection, which the collector
			// decides from the intent.
			//
			// It must not sit behind ShouldLog below: that answers whether the log wants
			// a row, and it says no to a successful ping — which is exactly the event the
			// pings counter exists to count.
			collector.Observe(metrics.Finished{
				ID:        sess.ID,
				Route:     sess.Route,
				Instance:  sess.Instance,
				Result:    sess.Result(),
				Intent:    sess.NextState,
				HasPlayer: sess.PlayerName != "",
				BytesUp:   sess.BytesUp,
				BytesDown: sess.BytesDown,
			})

			// The log is more selective than the metrics: a successful server list ping is
			// the highest-volume, least informative event there is, so it is dropped here
			// and counted above instead.
			if !sess.ShouldLog() {
				return
			}

			// The write must not be cancelled just because the process is stopping, or
			// shutdown would lose whatever ended last.
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()

			rec := store.SessionLogRecord{
				StartedAt:  sess.StartedAt,
				EndedAt:    sess.EndedAt,
				DurationMS: sess.Duration().Milliseconds(),
				ClientIP:   sess.ClientAddr,
				Host:       sess.Host,
				RawHost:    sess.RawHost,
				Protocol:   sess.Protocol,
				Intent:     sess.NextState,
				Route:      sess.Route,
				Instance:   sess.Instance,
				Backend:    sess.Backend,
				Player:     sess.PlayerName,
				BytesUp:    sess.BytesUp,
				BytesDown:  sess.BytesDown,
				Result:     sess.Result(),
			}
			if sess.Err != nil {
				rec.Error = sess.Err.Error()
			}
			if err := store.InsertSessionLog(writeCtx, st.DB(), rec); err != nil {
				// A log that cannot be written must not take a connection down with it;
				// the session has already ended by this point.
				logger.Warn("could not write the session log", "error", err)
			}
		},
		BackendStatus: func(name string) proxy.BackendStatus {
			result, ok := checker.Result(name)
			if !ok || !result.Known() {
				// Nothing is known yet. It is reported as unknown rather than
				// unreachable, so that an instance is not treated as down before
				// it has ever been probed.
				return proxy.BackendStatus{}
			}
			return proxy.BackendStatus{
				Known:       true,
				Healthy:     result.Healthy,
				VersionName: result.Version,
				Protocol:    result.Protocol,
				Online:      result.Players,
				Max:         result.MaxPlayers,
			}
		},
	}, listeners)
	if err != nil {
		return err
	}

	// Listener addresses are reported as configured rather than as bound, because
	// the panel is the place an operator checks what they asked for.
	boundAddrs := make([]string, 0, len(listeners))
	for _, l := range listeners {
		boundAddrs = append(boundAddrs, l.Bind)
	}

	// Account and role administration. The invariants it enforces — no change
	// may leave the panel without an administrator, and nobody may grant
	// authority they do not hold — are checked inside the transaction that makes
	// the change, so a refusal leaves nothing half-applied.
	accountService := accountsvc.New(st, logger)

	srv, err := api.New(api.Options{
		Store:    st,
		Config:   cfg,
		Logger:   logger,
		Version:  version,
		Commit:   commit,
		Accounts: accountService,
		Panel: &api.PanelData{
			// Read through the service rather than capturing a table, so the panel
			// always reports the routing that is actually in force.
			Table:     configService.Table,
			Writer:    configService,
			Sessions:  dataPlane.Sessions,
			Totals:    dataPlane.Totals,
			Listeners: func() []string { return boundAddrs },
			Health:    checker.Snapshot,
		},
	})
	if err != nil {
		return err
	}

	httpSrv := &http.Server{
		Addr:    cfg.Panel.Bind,
		Handler: srv.Handler(),
		// ReadHeaderTimeout bounds slowloris attacks on the header read.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// ReadTimeout and WriteTimeout are deliberately unset: the panel streams
		// Server-Sent Events, and a global write deadline would sever them.
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	go pruneSessions(ctx, st, logger, cfg.SessionRetention())
	go sampleMetrics(ctx, st, dataPlane, collector, cfg.MetricInterval(), logger)
	go maintainMetricHistory(ctx, st, cfg.MetricRetention(), cfg.MetricHourlyRetention(), logger)

	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.ListenAndServe() }()

	// The data plane runs under the same context, so a shutdown signal drains
	// both halves together.
	dataPlaneErr := make(chan error, 1)
	go func() { dataPlaneErr <- dataPlane.Start(ctx) }()

	logger.Info("panel listening",
		"address", cfg.Panel.Bind,
		"url", "http://"+cfg.Panel.Bind+"/",
		"dashboard_built", srv.DashboardBuilt(),
	)
	if !srv.DashboardBuilt() {
		logger.Warn("the embedded dashboard is the committed placeholder; run `pnpm install && pnpm build` in web/ and rebuild to get the real panel")
	}
	if len(cfg.Proxy.Routes) == 0 {
		logger.Warn("no proxy routes are configured; every player connection will be refused until routes exist")
	}

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("panel server: %w", err)
		}
		return nil

	case err := <-dataPlaneErr:
		if err != nil {
			return fmt.Errorf("minecraft data plane: %w", err)
		}
		return nil

	case <-ctx.Done():
		logger.Info("shutdown signal received, draining connections")

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		// The data plane stops accepting immediately and returns once in-flight
		// sessions finish, so players are not cut off mid-game by an upgrade.
		if err := <-dataPlaneErr; err != nil {
			return fmt.Errorf("minecraft data plane shutdown: %w", err)
		}
		return nil
	}
}

// bootstrapAdmin creates the first administrator account. On a fresh database
// the password is generated and printed once; afterwards it is never recoverable,
// which is the point of hashing it.
func bootstrapAdmin(ctx context.Context, st *store.Store, logger *slog.Logger) error {
	// The built-in roles are seeded first and unconditionally. An account's role
	// is a reference, so creating the first user before its role exists would
	// leave an account whose authority cannot be resolved — which, once
	// enforcement is in place, means an account that can do nothing at all.
	seeded, err := store.SeedPresetRoles(ctx, st.DB())
	if err != nil {
		return err
	}
	if seeded {
		logger.Info("seeded built-in roles", "roles", len(store.PresetRoles()))
	}

	n, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}

	username := os.Getenv("LARXY_ADMIN_USERNAME")
	if username == "" {
		username = "admin"
	}

	password, fromEnv := os.LookupEnv("LARXY_ADMIN_PASSWORD")
	generated := false
	if !fromEnv || password == "" {
		if password, err = generatePassword(); err != nil {
			return err
		}
		generated = true
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	// The first account is the full administrator: it is the seat from which
	// every other permission is granted.
	if _, err := store.CreateUser(ctx, st.DB(), username, hash, "admin"); err != nil {
		return err
	}

	if generated {
		rule := strings.Repeat("=", 70)
		fmt.Fprintf(os.Stderr, `
%s
 larxy: created the panel administrator account

   username:  %s
   password:  %s

 Write this down now. It is shown once and cannot be recovered, because only
 its argon2id hash is stored. To pick your own instead, set
 LARXY_ADMIN_PASSWORD before the first start (or delete the database and start
 over).
%s

`, rule, username, password, rule)
	} else {
		logger.Info("created panel administrator from LARXY_ADMIN_PASSWORD", "username", username)
	}
	return nil
}

func generatePassword() (string, error) {
	buf := make([]byte, 18)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate administrator password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// pruneSessions periodically removes expired login sessions. It shares the
// process context, so it stops on shutdown.
// sampleMetrics writes one row per route and instance per interval.
//
// The order inside the tick matters: the live snapshot is folded in first so that
// the bytes used since the last tick belong to the interval that is about to be
// written, and Flush then closes it.
func sampleMetrics(
	ctx context.Context,
	st *store.Store,
	server *proxy.Server,
	collector *metrics.Collector,
	interval time.Duration,
	logger *slog.Logger,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			// One last sample, so the final interval before a shutdown is not lost.
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			flushMetrics(writeCtx, st, server, collector, interval, logger)
			cancel()
			return
		case now := <-ticker.C:
			writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			flushMetrics(writeCtx, st, server, collector, interval, logger)
			cancel()
			_ = now
		}
	}
}

func flushMetrics(
	ctx context.Context,
	st *store.Store,
	server *proxy.Server,
	collector *metrics.Collector,
	interval time.Duration,
	logger *slog.Logger,
) {
	live := server.Sessions()
	lives := make([]metrics.Live, 0, len(live))
	for _, conn := range live {
		lives = append(lives, metrics.Live{
			ID:        conn.ID,
			Route:     conn.Route,
			Instance:  conn.Instance,
			HasPlayer: conn.PlayerName != "",
			BytesUp:   conn.BytesUp,
			BytesDown: conn.BytesDown,
		})
	}
	collector.ObserveLive(lives)

	// Aligned to the interval so rows land on a grid and an hourly roll-up buckets
	// them exactly rather than splitting a bucket at an arbitrary second.
	at := time.Now().Truncate(interval)
	samples := collector.Flush(at)
	if len(samples) == 0 {
		return
	}

	rows := make([]store.MetricSample, 0, len(samples))
	for _, sample := range samples {
		rows = append(rows, store.MetricSample{
			At:          sample.At,
			Route:       sample.Key.Route,
			Instance:    sample.Key.Instance,
			Connections: sample.Connections,
			Online:      sample.Online,
			Players:     sample.Players,
			BytesUp:     sample.BytesUp,
			BytesDown:   sample.BytesDown,
			Pings:       sample.Pings,
			Errors:      sample.Errors,
		})
	}
	if err := store.WriteMetricSamples(ctx, st, rows); err != nil {
		// A lost sample is a gap in a chart, not a reason to stop sampling.
		logger.Warn("could not write metric samples", "error", err, "rows", len(rows))
	}
}

// maintainMetricHistory folds raw samples into hourly buckets and prunes both
// tables.
//
// Hourly, because that is the granularity of what it produces: running it more
// often would only re-examine hours that cannot have aged out yet.
func maintainMetricHistory(
	ctx context.Context,
	st *store.Store,
	rawRetention time.Duration,
	hourlyRetention time.Duration,
	logger *slog.Logger,
) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rawCutoff := time.Now().Add(-rawRetention)
			folded, err := store.RollupMetricSamples(ctx, st, rawCutoff)
			if err != nil {
				logger.Warn("folding metric samples failed", "error", err)
			} else if folded > 0 {
				logger.Debug("folded metric samples into hourly buckets", "count", folded)
			}

			raw, hourly, err := store.DeleteMetricSamplesBefore(ctx, st,
				rawCutoff, time.Now().Add(-hourlyRetention))
			if err != nil {
				logger.Warn("pruning metric samples failed", "error", err)
				continue
			}
			if raw > 0 || hourly > 0 {
				logger.Debug("pruned metric samples", "raw", raw, "hourly", hourly)
			}
		}
	}
}

func pruneSessions(ctx context.Context, st *store.Store, logger *slog.Logger, retention time.Duration) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := st.DeleteExpiredAuthSessions(ctx, time.Now())
			if err != nil {
				logger.Warn("pruning expired sessions failed", "error", err)
				continue
			}
			if n > 0 {
				logger.Debug("pruned expired sessions", "count", n)
			}

			// The connection log is pruned on the same tick. Hourly granularity against
			// a retention measured in days means a row lives at most an hour past its
			// time, which nobody will notice.
			cutoff := time.Now().Add(-retention)
			pruned, err := store.DeleteSessionLogsBefore(ctx, st.DB(), cutoff)
			if err != nil {
				logger.Warn("pruning the connection log failed", "error", err)
				continue
			}
			if pruned > 0 {
				logger.Debug("pruned the connection log", "count", pruned)
			}
		}
	}
}
