package health

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/SeaMite43981045/larxy/internal/mcproto"
	"github.com/SeaMite43981045/larxy/internal/router"
)

// fakeServer answers a server list ping the way a real backend does.
type fakeServer struct {
	ln net.Listener
}

func newFakeServer(t *testing.T, respond bool, versionName string, protocol int32, online, max int) *fakeServer {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &fakeServer{ln: ln}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				if !respond {
					// Accept the connection and then say nothing at all, which is
					// what a hung or firewalled-but-listening backend looks like.
					time.Sleep(5 * time.Second)
					return
				}
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

				fr := mcproto.NewFrameReader(conn)
				if _, err := fr.ReadFrame(); err != nil { // handshake
					return
				}
				if _, err := fr.ReadFrame(); err != nil { // status request
					return
				}

				out, err := mcproto.EncodeStatusResponse(mcproto.StatusResponse{
					Version:     mcproto.StatusVersion{Name: versionName, Protocol: protocol},
					Players:     &mcproto.StatusPlayers{Online: online, Max: max},
					Description: mcproto.TextDescription("health check target"),
				})
				if err != nil {
					return
				}
				_, _ = conn.Write(out)
			}()
		}
	}()

	t.Cleanup(func() { ln.Close() })
	return s
}

func (s *fakeServer) addr() string { return s.ln.Addr().String() }

func TestProbeHealthyBackend(t *testing.T) {
	srv := newFakeServer(t, true, "Paper 26.1.2", 775, 3, 20)

	res := Probe(context.Background(), srv.addr(), 2*time.Second)

	if !res.Healthy {
		t.Fatalf("probe reported unhealthy: %s", res.Error)
	}
	if !res.Known() {
		t.Error("a completed probe should be reported as known")
	}
	if res.Version != "Paper 26.1.2" {
		t.Errorf("version = %q", res.Version)
	}
	if res.Protocol != 775 {
		t.Errorf("protocol = %d, want 775", res.Protocol)
	}
	if res.Players != 3 || res.MaxPlayers != 20 {
		t.Errorf("players = %d/%d, want 3/20", res.Players, res.MaxPlayers)
	}
	if res.MOTD != "health check target" {
		t.Errorf("motd = %q", res.MOTD)
	}
}

func TestProbeUnreachableBackend(t *testing.T) {
	// Nothing is listening on port 1 of loopback.
	res := Probe(context.Background(), "127.0.0.1:1", 500*time.Millisecond)

	if res.Healthy {
		t.Fatal("probe reported a closed port as healthy")
	}
	if res.Error == "" {
		t.Error("a failed probe should carry an explanation")
	}
	if !res.Known() {
		t.Error("a failed probe is still a completed check")
	}
}

func TestProbeSilentBackendTimesOut(t *testing.T) {
	// The connection succeeds, so a checker that only proved "the port is open"
	// would call this healthy. It must not.
	srv := newFakeServer(t, false, "", 0, 0, 0)

	started := time.Now()
	res := Probe(context.Background(), srv.addr(), 400*time.Millisecond)
	elapsed := time.Since(started)

	if res.Healthy {
		t.Fatal("a backend that never answers was reported healthy")
	}
	if res.Error == "" {
		t.Error("expected a timeout explanation")
	}
	if elapsed > 3*time.Second {
		t.Errorf("probe took %v, so its deadline is not bounding the exchange", elapsed)
	}
}

func TestProbeRejectsMalformedAddress(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "127.0.0.1:notaport", ""} {
		res := Probe(context.Background(), addr, 200*time.Millisecond)
		if res.Healthy {
			t.Errorf("Probe(%q) reported healthy", addr)
		}
		if res.Error == "" {
			t.Errorf("Probe(%q) gave no explanation", addr)
		}
	}
}

func TestCheckerSnapshotsAndPrunesRemovedInstances(t *testing.T) {
	alive := newFakeServer(t, true, "Paper", 775, 0, 20)

	var instances []*router.Instance
	instances = []*router.Instance{
		{Name: "alive", Address: alive.addr()},
		{Name: "dead", Address: "127.0.0.1:1"},
	}

	c := New(Options{
		Instances: func() []*router.Instance { return instances },
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Interval:  50 * time.Millisecond,
		Timeout:   500 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for {
		snap := c.Snapshot()
		if len(snap) == 2 && snap["alive"].Known() && snap["dead"].Known() {
			if !snap["alive"].Healthy {
				t.Fatalf("the reachable instance was reported unhealthy: %s", snap["alive"].Error)
			}
			if snap["dead"].Healthy {
				t.Fatal("the unreachable instance was reported healthy")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("checker never produced results for both instances: %+v", c.Snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Removing an instance must remove its result, or the panel keeps showing a
	// backend that no longer exists.
	instances = instances[:1]

	deadline = time.Now().Add(5 * time.Second)
	for {
		if _, ok := c.Snapshot()["dead"]; !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stale result survived: %+v", c.Snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
