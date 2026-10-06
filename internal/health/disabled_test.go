package health

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/SeaMite43981045/larxy/internal/router"
)

// TestDisabledInstancesAreNotProbed locks in the rule that a disabled backend does
// not get a health result.
//
// Probing one produced the worst kind of panel: a green dot, a version and a player
// count for a backend that routing skips entirely, so an operator looking at
// "healthy" could not see why every player was told there was no backend.
func TestDisabledInstancesAreNotProbed(t *testing.T) {
	alive := newFakeServer(t, true, "Paper", 775, 0, 20)

	// The disabled instance points at a real, answering server on purpose: if it were
	// merely unreachable the test would pass for the wrong reason.
	disabled := false
	var instances []*router.Instance
	instances = []*router.Instance{
		{Name: "live", Address: alive.addr()},
		{Name: "paused", Address: alive.addr(), Enabled: &disabled},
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

	// Wait for the enabled one to be probed, which means a round has completed.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if snap := c.Snapshot(); snap["live"].Known() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the enabled instance was never probed: %+v", c.Snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// And then keep watching for a couple of rounds, so a probe that only happened to
	// land late would still be caught.
	for i := 0; i < 5; i++ {
		time.Sleep(60 * time.Millisecond)
		if res, ok := c.Snapshot()["paused"]; ok {
			t.Fatalf("a disabled instance was probed: healthy=%v at=%v", res.Healthy, res.CheckedAt)
		}
	}

	// Enabling it brings it into the rotation and into the probing.
	enabled := true
	instances[1].Enabled = &enabled

	deadline = time.Now().Add(5 * time.Second)
	for {
		if res, ok := c.Snapshot()["paused"]; ok && res.Known() {
			if !res.Healthy {
				t.Fatalf("the re-enabled instance was reported unhealthy: %s", res.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a re-enabled instance was never probed: %+v", c.Snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestDisablingAnInstanceDropsItsResult covers the other direction: a backend that
// was healthy and is then taken out of rotation must lose the green dot rather than
// keep it.
func TestDisablingAnInstanceDropsItsResult(t *testing.T) {
	alive := newFakeServer(t, true, "Paper", 775, 0, 20)

	enabled := true
	instances := []*router.Instance{
		{Name: "only", Address: alive.addr(), Enabled: &enabled},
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
		if res, ok := c.Snapshot()["only"]; ok && res.Healthy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the instance was never reported healthy: %+v", c.Snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}

	enabled = false

	deadline = time.Now().Add(5 * time.Second)
	for {
		if _, ok := c.Snapshot()["only"]; !ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the result survived being disabled: %+v", c.Snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
