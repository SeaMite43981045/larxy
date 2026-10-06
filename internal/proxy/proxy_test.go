package proxy

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/SeaMite43981045/larxy/internal/mcproto"
	"github.com/SeaMite43981045/larxy/internal/router"
)

// fakeBackend is a stand-in for a Minecraft server. It records every byte it
// receives and replies with a canned response, which is enough to prove that the
// proxy forwards in both directions without altering a byte.
type fakeBackend struct {
	ln net.Listener

	received chan []byte
}

func newFakeBackend(t *testing.T) *fakeBackend {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake backend: %v", err)
	}

	b := &fakeBackend{ln: ln, received: make(chan []byte, 1)}

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		var buf bytes.Buffer
		// Read until the client goes away, so the assertion sees the whole stream.
		_, _ = io.Copy(&buf, conn)
		b.received <- buf.Bytes()

		// Only reached once the client half-closes, which the proxy performs.
		_, _ = conn.Write(fakeEncryptionRequest())
	}()

	t.Cleanup(func() { ln.Close() })
	return b
}

func (b *fakeBackend) addr() string { return b.ln.Addr().String() }

// fakeEncryptionRequest is a server-to-client packet the proxy must pass through
// untouched. Its contents do not matter beyond being distinguishable.
func fakeEncryptionRequest() []byte {
	return mcproto.EncodeFrame(0x01, []byte("fake-encryption-request"))
}

// testProxy wires a proxy in front of backends and returns its address.
func testProxy(t *testing.T, routes []router.Route, opts func(*Options)) (string, <-chan Session) {
	t.Helper()

	table, err := router.NewTable(routes)
	if err != nil {
		t.Fatalf("build routing table: %v", err)
	}

	sessions := make(chan Session, 8)

	options := Options{
		Routes: table,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnSession: func(s Session) {
			sessions <- s
		},
		UnmatchedMOTD: "no such server",
		// Options built directly (rather than through config defaults) get zero
		// values, so anything a test relies on must be set here.
		AnswerUnmatchedStatus: true,
		StatusExchangeTimeout: 300 * time.Millisecond,
	}
	if opts != nil {
		opts(&options)
	}

	srv, err := New(options, []Listener{{Bind: "127.0.0.1:0"}})
	if err != nil {
		t.Fatalf("proxy.New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	go func() { _ = srv.Start(ctx) }()

	// Start binds synchronously, but it runs in a goroutine here, so wait for the
	// address rather than guessing a port.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if addrs := srv.Addrs(); len(addrs) > 0 {
			return addrs[0], sessions
		}
		if time.Now().After(deadline) {
			t.Fatal("proxy never reported a bound address")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func handshake(host string, nextState int32) []byte {
	payload := mcproto.AppendVarInt(nil, 767)
	payload = mcproto.AppendString(payload, host)
	payload = append(payload, 0x63, 0xDD) // port 25565
	payload = mcproto.AppendVarInt(payload, nextState)
	return mcproto.EncodeFrame(mcproto.PacketIDHandshake, payload)
}

func loginStart(name string) []byte {
	return mcproto.EncodeFrame(mcproto.PacketIDLoginStart, mcproto.AppendString(nil, name))
}

func statusRequest() []byte {
	return mcproto.EncodeFrame(mcproto.PacketIDStatusRequest, nil)
}

func pingRequest(payload []byte) []byte {
	return mcproto.EncodeFrame(mcproto.PacketIDPing, payload)
}

func waitForSession(t *testing.T, sessions <-chan Session) Session {
	t.Helper()
	select {
	case s := <-sessions:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no session was reported")
		return Session{}
	}
}

func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// TestForwardsHandshakeAndLoginStartVerbatim is the core correctness property:
// what the backend receives is byte-identical to what the client sent, including
// the handshake that the proxy had to parse.
func TestForwardsHandshakeAndLoginStartVerbatim(t *testing.T) {
	backend := newFakeBackend(t)

	proxyAddr, sessions := testProxy(t, []router.Route{{
		Name:     "survival",
		Hosts:    []string{"survival.example.com"},
		Backends: []router.Backend{{Address: backend.addr()}},
	}}, nil)

	conn := dial(t, proxyAddr)

	handshakeBytes := handshake("survival.example.com", mcproto.StateLogin)
	loginBytes := loginStart("Notch")

	// Write both in a single call: a real client puts the handshake and the login
	// start in the same TCP segment, and that is exactly the case where a proxy
	// that only replays "the bytes it consumed" loses the second packet.
	if _, err := conn.Write(append(append([]byte{}, handshakeBytes...), loginBytes...)); err != nil {
		t.Fatalf("write: %v", err)
	}

	// The backend needs to see end-of-stream before it reports what it read.
	_ = conn.(*net.TCPConn).CloseWrite()

	select {
	case got := <-backend.received:
		want := append(append([]byte{}, handshakeBytes...), loginBytes...)
		if !bytes.Equal(got, want) {
			t.Errorf("backend received % x\nwant            % x", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backend never reported what it received")
	}

	sess := waitForSession(t, sessions)
	if sess.PlayerName != "Notch" {
		t.Errorf("player name = %q, want Notch", sess.PlayerName)
	}
	if sess.Route != "survival" {
		t.Errorf("route = %q, want survival", sess.Route)
	}
	if sess.Backend != backend.addr() {
		t.Errorf("backend = %q, want %q", sess.Backend, backend.addr())
	}
	if sess.Host != "survival.example.com" {
		t.Errorf("host = %q", sess.Host)
	}
	if sess.Protocol != 767 {
		t.Errorf("protocol = %d, want 767", sess.Protocol)
	}
}

// TestForwardsWhenFramesArriveSeparately covers the other delivery pattern: the
// handshake in one segment and the login start in the next.
func TestForwardsWhenFramesArriveSeparately(t *testing.T) {
	backend := newFakeBackend(t)

	proxyAddr, sessions := testProxy(t, []router.Route{{
		Name:     "survival",
		Hosts:    []string{"survival.example.com"},
		Backends: []router.Backend{{Address: backend.addr()}},
	}}, nil)

	conn := dial(t, proxyAddr)

	handshakeBytes := handshake("survival.example.com", mcproto.StateLogin)
	loginBytes := loginStart("Alex")

	if _, err := conn.Write(handshakeBytes); err != nil {
		t.Fatalf("write handshake: %v", err)
	}
	// A brief pause guarantees the second frame arrives after the first has been
	// parsed and forwarded.
	time.Sleep(100 * time.Millisecond)
	if _, err := conn.Write(loginBytes); err != nil {
		t.Fatalf("write login start: %v", err)
	}

	_ = conn.(*net.TCPConn).CloseWrite()

	select {
	case got := <-backend.received:
		want := append(append([]byte{}, handshakeBytes...), loginBytes...)
		if !bytes.Equal(got, want) {
			t.Errorf("backend received % x\nwant            % x", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backend never reported what it received")
	}

	if sess := waitForSession(t, sessions); sess.PlayerName != "Alex" {
		t.Errorf("player name = %q, want Alex", sess.PlayerName)
	}
}

// TestHandshakeWithForgeTokenIsForwardedUntouched guards the promise that the
// proxy never re-encodes what it parses. A modded client's extra handshake data
// must survive.
func TestHandshakeWithForgeTokenIsForwardedUntouched(t *testing.T) {
	backend := newFakeBackend(t)

	proxyAddr, _ := testProxy(t, []router.Route{{
		Name:     "modded",
		Hosts:    []string{"modded.example.com"},
		Backends: []router.Backend{{Address: backend.addr()}},
	}}, nil)

	conn := dial(t, proxyAddr)

	// The route is matched on the part before the null byte, but the full token
	// must reach the backend verbatim.
	handshakeBytes := handshake("modded.example.com\x00FML3\x00", mcproto.StateLogin)
	if _, err := conn.Write(handshakeBytes); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = conn.(*net.TCPConn).CloseWrite()

	select {
	case got := <-backend.received:
		if !bytes.Equal(got, handshakeBytes) {
			t.Errorf("backend received % x\nwant            % x", got, handshakeBytes)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backend never reported what it received")
	}
}

// TestBackendResponseReachesClient checks the server-to-client direction.
func TestBackendResponseReachesClient(t *testing.T) {
	backend := newFakeBackend(t)

	proxyAddr, _ := testProxy(t, []router.Route{{
		Name:     "survival",
		Hosts:    []string{"survival.example.com"},
		Backends: []router.Backend{{Address: backend.addr()}},
	}}, nil)

	conn := dial(t, proxyAddr)
	if _, err := conn.Write(handshake("survival.example.com", mcproto.StateLogin)); err != nil {
		t.Fatalf("write: %v", err)
	}
	// Half-close makes the fake backend flush its canned reply.
	_ = conn.(*net.TCPConn).CloseWrite()

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read from backend through the proxy: %v", err)
	}

	want := fakeEncryptionRequest()
	if !bytes.Equal(got, want) {
		t.Errorf("client received % x, want % x", got, want)
	}
}

// TestUnmatchedNameGetsStatusResponse covers the no-route path for a hostname
// that looks like a typo rather than a port scan.
func TestUnmatchedNameGetsStatusResponse(t *testing.T) {
	proxyAddr, sessions := testProxy(t, []router.Route{{
		Name:     "survival",
		Hosts:    []string{"survival.example.com"},
		Backends: []router.Backend{{Address: "127.0.0.1:1"}},
	}}, nil)

	conn := dial(t, proxyAddr)

	// Handshake and status request in one segment: the proxy answers from the
	// same buffered reader, so nothing needs to arrive later.
	stream := append(handshake("typo.example.com", mcproto.StateStatus), statusRequest()...)
	if _, err := conn.Write(stream); err != nil {
		t.Fatalf("write: %v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	fr := mcproto.NewFrameReader(conn)

	frame, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("read status response: %v", err)
	}
	if frame.PacketID != mcproto.PacketIDStatusResponse {
		t.Fatalf("packet id = 0x%02X, want status response 0x00", frame.PacketID)
	}

	doc, err := mcproto.ReadString(bytes.NewReader(frame.Payload))
	if err != nil {
		t.Fatalf("decode status document: %v", err)
	}
	if !bytes.Contains([]byte(doc), []byte("no such server")) {
		t.Errorf("status document does not carry the configured message: %s", doc)
	}
	// The client's protocol number must come back, or the entry shows as
	// version-incompatible and the message is hidden.
	if !bytes.Contains([]byte(doc), []byte(`"protocol":767`)) {
		t.Errorf("status document does not echo the client protocol: %s", doc)
	}

	if sess := waitForSession(t, sessions); sess.Route != "" {
		t.Errorf("unmatched session reported a route: %q", sess.Route)
	}
}

// TestUnmatchedNamePingGetsPong follows the status exchange to its end. A client
// that receives a status response but no pong treats the listing as failed.
func TestUnmatchedNamePingGetsPong(t *testing.T) {
	proxyAddr, _ := testProxy(t, []router.Route{{
		Name:     "survival",
		Hosts:    []string{"survival.example.com"},
		Backends: []router.Backend{{Address: "127.0.0.1:1"}},
	}}, nil)

	conn := dial(t, proxyAddr)

	payload := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	// Ping first, skipping the status request entirely: the protocol allows it.
	stream := append(handshake("typo.example.com", mcproto.StateStatus), pingRequest(payload)...)
	if _, err := conn.Write(stream); err != nil {
		t.Fatalf("write: %v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	fr := mcproto.NewFrameReader(conn)

	if _, err := fr.ReadFrame(); err != nil {
		t.Fatalf("read status response: %v", err)
	}
	pong, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("read pong: %v", err)
	}
	if pong.PacketID != mcproto.PacketIDPing {
		t.Fatalf("packet id = 0x%02X, want pong 0x01", pong.PacketID)
	}
	if !bytes.Equal(pong.Payload, payload) {
		t.Errorf("pong payload = % x, want % x", pong.Payload, payload)
	}
}

// TestBareIPGetsNothing checks the anti-scanning behaviour: a bare address gets
// silence so the proxy does not advertise itself to a port scanner.
func TestBareIPGetsNothing(t *testing.T) {
	proxyAddr, _ := testProxy(t, []router.Route{{
		Name:     "survival",
		Hosts:    []string{"survival.example.com"},
		Backends: []router.Backend{{Address: "127.0.0.1:1"}},
	}}, nil)

	conn := dial(t, proxyAddr)
	if _, err := conn.Write(handshake("203.0.113.9", mcproto.StateStatus)); err != nil {
		t.Fatalf("write: %v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1)
	if n, err := conn.Read(buf); err == nil || n > 0 {
		t.Errorf("a bare IP received %d bytes, want none", n)
	}
}

// TestLegacyPingGetsKickResponse covers pre-1.7 clients.
func TestLegacyPingGetsKickResponse(t *testing.T) {
	proxyAddr, sessions := testProxy(t, nil, nil)

	conn := dial(t, proxyAddr)
	if _, err := conn.Write([]byte{0xFE, 0x01}); err != nil {
		t.Fatalf("write: %v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 3)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read legacy kick: %v", err)
	}
	if buf[0] != 0xFF {
		t.Errorf("first byte = 0x%02X, want 0xFF", buf[0])
	}

	if sess := waitForSession(t, sessions); sess.Err != ErrLegacyPing {
		t.Errorf("session error = %v, want ErrLegacyPing", sess.Err)
	}
}

// TestDefaultRouteIsUsedWhenHostMatchesNothing covers the per-listener fallback.
func TestDefaultRouteIsUsedWhenHostMatchesNothing(t *testing.T) {
	backend := newFakeBackend(t)

	table, err := router.NewTable([]router.Route{{
		Name:     "lobby",
		Hosts:    []string{"lobby.example.com"},
		Backends: []router.Backend{{Address: backend.addr()}},
	}})
	if err != nil {
		t.Fatalf("NewTable: %v", err)
	}

	srv, err := New(Options{
		Routes: table,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, []Listener{{Bind: "127.0.0.1:0", DefaultRoute: "lobby"}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Start(ctx) }()

	var addr string
	deadline := time.Now().Add(5 * time.Second)
	for addr == "" {
		if addrs := srv.Addrs(); len(addrs) > 0 {
			addr = addrs[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("proxy never bound")
		}
		time.Sleep(5 * time.Millisecond)
	}

	conn := dial(t, addr)
	if _, err := conn.Write(handshake("anything.example.com", mcproto.StateLogin)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = conn.(*net.TCPConn).CloseWrite()

	select {
	case got := <-backend.received:
		if !bytes.Equal(got, handshake("anything.example.com", mcproto.StateLogin)) {
			t.Errorf("default route forwarded % x", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the default route was not used")
	}
}

// TestNoRouteForLoginClosesWithoutBackend checks that a login for an unknown
// hostname is refused rather than forwarded anywhere.
func TestNoRouteForLoginClosesWithoutBackend(t *testing.T) {
	proxyAddr, sessions := testProxy(t, []router.Route{{
		Name:     "survival",
		Hosts:    []string{"survival.example.com"},
		Backends: []router.Backend{{Address: "127.0.0.1:1"}},
	}}, nil)

	conn := dial(t, proxyAddr)
	if _, err := conn.Write(handshake("typo.example.com", mcproto.StateLogin)); err != nil {
		t.Fatalf("write: %v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1)
	if n, err := conn.Read(buf); err == nil || n > 0 {
		t.Errorf("login for an unmatched host received %d bytes, want a closed connection", n)
	}

	if sess := waitForSession(t, sessions); sess.Err != ErrNoRoute {
		t.Errorf("session error = %v, want ErrNoRoute", sess.Err)
	}
}

// TestBackendDialFailureIsReported covers an unreachable backend on the login
// path, which must fail closed rather than hang until the client gives up.
func TestBackendDialFailureIsReported(t *testing.T) {
	// Port 1 on loopback is not listening.
	proxyAddr, sessions := testProxy(t, []router.Route{{
		Name:     "dead",
		Hosts:    []string{"dead.example.com"},
		Backends: []router.Backend{{Address: "127.0.0.1:1"}},
	}}, func(o *Options) { o.BackendDialTimeout = 500 * time.Millisecond })

	conn := dial(t, proxyAddr)
	if _, err := conn.Write(handshake("dead.example.com", mcproto.StateLogin)); err != nil {
		t.Fatalf("write: %v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1)
	if n, err := conn.Read(buf); err == nil || n > 0 {
		t.Errorf("unreachable backend produced %d bytes, want a closed connection", n)
	}

	if sess := waitForSession(t, sessions); sess.Err == nil {
		t.Error("session reported no error for an unreachable backend")
	}
}

// TestSilentClientIsDropped checks the handshake deadline: an idle connection
// must not hold a file descriptor indefinitely.
func TestSilentClientIsDropped(t *testing.T) {
	proxyAddr, sessions := testProxy(t, []router.Route{{
		Name:     "survival",
		Hosts:    []string{"survival.example.com"},
		Backends: []router.Backend{{Address: "127.0.0.1:1"}},
	}}, func(o *Options) { o.HandshakeTimeout = 200 * time.Millisecond })

	conn := dial(t, proxyAddr)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))

	buf := make([]byte, 1)
	if n, err := conn.Read(buf); err == nil || n > 0 {
		t.Errorf("silent client received %d bytes, want a closed connection", n)
	}

	if sess := waitForSession(t, sessions); sess.Err == nil {
		t.Error("silent client produced no error")
	}
}
