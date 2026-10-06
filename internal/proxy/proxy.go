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
	"sync"
	"sync/atomic"
	"time"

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
	// UnmatchedMOTD is shown when a hostname resolves to no route.
	UnmatchedMOTD string
	// BackendDownMOTD is shown when a route exists but no backend answers.
	BackendDownMOTD string
	// AnswerUnmatchedStatus controls whether an unmatched hostname receives a
	// status response. A bare IP literal never does, which keeps the proxy from
	// announcing itself to port scanners.
	AnswerUnmatchedStatus bool

	// OnSession, when set, receives one record per finished connection.
	OnSession func(Session)
}

// Session is one finished player connection as the proxy saw it.
//
// It is the only thing the proxy reports upward. Metrics, logging, webhook
// notifications and the eventual database writer all consume this, which keeps
// connection handling free of any knowledge about where the data goes.
type Session struct {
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

		wg.Add(1)
		go func() {
			defer wg.Done()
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
			s.serveOwnStatus(conn, fr, hs, s.opts.UnmatchedMOTD)
		}
		return
	}
	sess.Route = route.Name

	instance, ok := table.Pick(route)
	if !ok {
		// Every instance of the route is disabled, which is a configuration
		// state rather than a fault: report it the same way as an unreachable
		// backend so an operator sees a message instead of a hang.
		sess.Err = ErrNoBackend
		s.opts.Logger.Warn("route has no enabled instance", "route", route.Name)
		if hs.WantsStatus() {
			s.serveOwnStatus(conn, fr, hs, s.opts.BackendDownMOTD)
		}
		return
	}
	sess.Instance = instance.Name
	sess.Backend = instance.Address
	tracked.SetRoute(route.Name, instance.Name, instance.Address)

	dialCtx, cancel := context.WithTimeout(ctx, s.opts.BackendDialTimeout)
	defer cancel()

	var dialer net.Dialer
	upstream, err := dialer.DialContext(dialCtx, "tcp", instance.Address)
	if err != nil {
		sess.Err = fmt.Errorf("dial instance %s at %s: %w", instance.Name, instance.Address, err)
		s.opts.Logger.Warn("instance unreachable",
			"route", route.Name, "instance", instance.Name, "address", instance.Address, "error", err)
		if hs.WantsStatus() {
			s.serveOwnStatus(conn, fr, hs, s.opts.BackendDownMOTD)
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

	// The handshake is forwarded exactly as it arrived. Re-encoding it would drop
	// anything larxy does not model — Forge's "\0FML3\0" token, for example —
	// turning a working modded client into a mysterious failure.
	if _, err := writeAll(tracked.UpWriter(upstream), handshakeFrame.Raw); err != nil {
		sess.Err = fmt.Errorf("forward handshake: %w", err)
		return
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

	sess.BytesUp = s.pumpClient(upstream, conn, fr, hs, &sess, tracked)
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
func (s *Server) pumpClient(backend net.Conn, client net.Conn, fr *mcproto.FrameReader, hs mcproto.Handshake, sess *Session, tracked *Tracked) int64 {
	var written int64

	if hs.WantsLogin() {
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
	}

	n, err := io.Copy(tracked.UpWriter(backend), fr.Buffered())
	written += n
	if err != nil && sess.Err == nil {
		sess.Err = err
	}
	return written
}

// serveOwnStatus answers a server list ping entirely inside the proxy.
//
// The client's frames are read from the same FrameReader that consumed the
// handshake, so a status request that arrived in the same TCP segment as the
// handshake is still seen. Creating a fresh reader over the socket here — the
// mistake that made mc-router's fallback wait for a timeout and then never send
// its pong — would lose exactly those bytes.
func (s *Server) serveOwnStatus(conn net.Conn, fr *mcproto.FrameReader, hs mcproto.Handshake, motd string) {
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
			if !s.writeStatus(conn, hs, motd) {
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
				if !s.writeStatus(conn, hs, motd) {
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

func (s *Server) writeStatus(conn net.Conn, hs mcproto.Handshake, motd string) bool {
	out, err := mcproto.EncodeStatusResponse(mcproto.StatusResponse{
		// The client's own protocol number is echoed back. Replying with a fixed
		// value makes the client mark the entry as version-incompatible and hide
		// the message entirely.
		Version:     mcproto.StatusVersion{Name: s.opts.StatusVersionName, Protocol: hs.ProtocolVersion},
		Description: mcproto.TextDescription(motd),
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
	default:
		attrs = append(attrs, "error", sess.Err)
		s.opts.Logger.Warn("session ended with an error", attrs...)
	}
}
