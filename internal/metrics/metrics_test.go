package metrics

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func newCollector() *Collector {
	c := New()
	c.now = func() time.Time { return t0 }
	return c
}

func keyOf(sample Sample) string { return sample.Key.Route + "/" + sample.Key.Instance }

func TestFlushReturnsWhatHappened(t *testing.T) {
	c := newCollector()

	c.Observe(Finished{ID: "a", Route: "r", Instance: "i", Result: "ok", Intent: 2, BytesUp: 100, BytesDown: 500})
	c.Observe(Finished{ID: "b", Route: "r", Instance: "i", Result: "ok", Intent: 1, BytesUp: 10, BytesDown: 90})

	samples := c.Flush(t0)
	if len(samples) != 1 {
		t.Fatalf("got %d samples, want 1", len(samples))
	}
	got := samples[0]
	if got.Connections != 1 {
		t.Errorf("Connections = %d, want 1 (the login)", got.Connections)
	}
	if got.Pings != 1 {
		t.Errorf("Pings = %d, want 1 (the status ping)", got.Pings)
	}
	if got.BytesUp != 110 || got.BytesDown != 590 {
		t.Errorf("bytes = %d/%d, want 110/590", got.BytesUp, got.BytesDown)
	}
	if !got.At.Equal(t0) {
		t.Errorf("At = %v, want %v", got.At, t0)
	}
}

func TestAStatusPingIsNotAConnection(t *testing.T) {
	c := newCollector()
	// A client with the multiplayer menu open pings once a second. Counting those as
	// connections would make every chart show traffic that no player generated.
	c.Observe(Finished{Route: "r", Instance: "i", Result: "ok", Intent: 1})

	samples := c.Flush(t0)
	if samples[0].Connections != 0 {
		t.Errorf("Connections = %d, want 0", samples[0].Connections)
	}
	if samples[0].Pings != 1 {
		t.Errorf("Pings = %d, want 1", samples[0].Pings)
	}
}

func TestLongLivedBytesAreCountedAsTheyHappen(t *testing.T) {
	c := newCollector()

	// First interval: the connection has sent 100 bytes.
	c.ObserveLive([]Live{{ID: "a", Route: "r", Instance: "i", HasPlayer: true, BytesUp: 100}})
	first := c.Flush(t0)
	if first[0].BytesUp != 100 {
		t.Fatalf("first interval counted %d bytes, want 100", first[0].BytesUp)
	}
	if first[0].Online != 1 || first[0].Players != 1 {
		t.Errorf("online/players = %d/%d, want 1/1", first[0].Online, first[0].Players)
	}

	// Second interval: 250 more. Only the growth belongs to this interval — counting
	// the total again would make one long session look like continuous new traffic.
	c.ObserveLive([]Live{{ID: "a", Route: "r", Instance: "i", HasPlayer: true, BytesUp: 350}})
	second := c.Flush(t0.Add(10 * time.Second))
	if second[0].BytesUp != 250 {
		t.Errorf("second interval counted %d bytes, want 250", second[0].BytesUp)
	}

	// And the final report adds only what the snapshot had not already seen.
	c.Observe(Finished{ID: "a", Route: "r", Instance: "i", Result: "ok", Intent: 2, BytesUp: 400})
	third := c.Flush(t0.Add(20 * time.Second))
	if third[0].BytesUp != 50 {
		t.Errorf("final interval counted %d bytes, want the remaining 50", third[0].BytesUp)
	}
}

func TestOnlineIsASnapshotNotASum(t *testing.T) {
	c := newCollector()

	c.ObserveLive([]Live{
		{ID: "a", Route: "r", Instance: "i", HasPlayer: true},
		{ID: "b", Route: "r", Instance: "i", HasPlayer: true},
	})
	c.Flush(t0)

	// One of them leaves. The next sample has to say one, not three.
	c.ObserveLive([]Live{{ID: "b", Route: "r", Instance: "i", HasPlayer: true}})
	samples := c.Flush(t0.Add(10 * time.Second))
	if len(samples) != 1 {
		t.Fatalf("got %d samples, want 1", len(samples))
	}
	if samples[0].Online != 1 || samples[0].Players != 1 {
		t.Errorf("online/players = %d/%d, want 1/1", samples[0].Online, samples[0].Players)
	}
}

func TestOnlineDropsToZeroWhenEveryoneLeaves(t *testing.T) {
	c := newCollector()
	c.ObserveLive([]Live{{ID: "a", Route: "r", Instance: "i", HasPlayer: true}})
	c.Flush(t0)

	// Nobody live, but the connection has not reported yet. The sample has to say
	// zero rather than repeating the previous count.
	c.ObserveLive(nil)
	samples := c.Flush(t0.Add(10 * time.Second))
	if samples[0].Online != 0 {
		t.Errorf("Online = %d, want 0", samples[0].Online)
	}
}

func TestConfiguredStatesAreNotErrors(t *testing.T) {
	c := newCollector()
	for _, result := range []string{"maintenance", "refused", "ok", "closed", "legacy_ping"} {
		c.Observe(Finished{Route: "r", Instance: "i", Result: result, Intent: 2})
	}
	samples := c.Flush(t0)
	if samples[0].Errors != 0 {
		t.Errorf("Errors = %d, want 0: maintenance and a name refusal are configured states", samples[0].Errors)
	}
}

func TestFailuresAreErrors(t *testing.T) {
	c := newCollector()
	for _, result := range []string{"no_route", "no_backend", "error"} {
		c.Observe(Finished{Route: "r", Instance: "i", Result: result, Intent: 2})
	}
	samples := c.Flush(t0)
	if samples[0].Errors != 3 {
		t.Errorf("Errors = %d, want 3", samples[0].Errors)
	}
}

func TestRoutesAreKeptApart(t *testing.T) {
	c := newCollector()
	c.Observe(Finished{ID: "a", Route: "one", Instance: "i", Result: "ok", Intent: 2, BytesUp: 10})
	c.Observe(Finished{ID: "b", Route: "two", Instance: "i", Result: "ok", Intent: 2, BytesUp: 20})

	samples := c.Flush(t0)
	if len(samples) != 2 {
		t.Fatalf("got %d samples, want one per route", len(samples))
	}
	seen := map[string]int64{}
	for _, sample := range samples {
		seen[keyOf(sample)] = sample.BytesUp
	}
	if seen["one/i"] != 10 || seen["two/i"] != 20 {
		t.Errorf("samples = %v", seen)
	}
}

func TestAnIdleIntervalReportsZeroThenStops(t *testing.T) {
	c := newCollector()
	c.Observe(Finished{Route: "r", Instance: "i", Result: "ok", Intent: 2, BytesUp: 10})
	c.Flush(t0)

	// A route that has gone quiet keeps reporting zero for a while, so a chart shows
	// the count fall to zero rather than the line simply stopping. A route going
	// quiet is the event an operator most wants to see.
	for i := 1; i <= idleFlushes; i++ {
		samples := c.Flush(t0.Add(time.Duration(i) * 10 * time.Second))
		if len(samples) != 1 {
			t.Fatalf("interval %d: got %d samples, want one zero row", i, len(samples))
		}
		if samples[0].Online != 0 || samples[0].Connections != 0 || samples[0].BytesUp != 0 {
			t.Errorf("interval %d: sample = %+v, want zeroes", i, samples[0])
		}
	}

	// And then it is forgotten, so an abandoned route does not write rows forever.
	if samples := c.Flush(t0.Add(time.Duration(idleFlushes+2) * 10 * time.Second)); len(samples) != 0 {
		t.Errorf("got %d samples after the grace period, want 0", len(samples))
	}
}

func TestASessionThatEndsImmediatelyIsStillCounted(t *testing.T) {
	c := newCollector()
	// Never live in a snapshot: refused before there was anything to track.
	c.Observe(Finished{ID: "a", Route: "r", Instance: "i", Result: "no_route", Intent: 2, BytesUp: 5})

	samples := c.Flush(t0)
	if samples[0].BytesUp != 5 {
		t.Errorf("BytesUp = %d, want 5", samples[0].BytesUp)
	}
	if samples[0].Errors != 1 {
		t.Errorf("Errors = %d, want 1", samples[0].Errors)
	}
}

func TestRecordsAreForgottenAfterTheyGoStale(t *testing.T) {
	c := newCollector()

	// A connection is seen live and then never reports and never appears again.
	c.ObserveLive([]Live{{ID: "gone", Route: "r", Instance: "i"}})
	if c.Tracked() != 1 {
		t.Fatalf("Tracked = %d, want 1", c.Tracked())
	}

	// Within the grace period it is kept: a report could still be in flight, and
	// forgetting it early would double-count its bytes.
	c.now = func() time.Time { return t0.Add(time.Minute) }
	c.ObserveLive(nil)
	if c.Tracked() != 1 {
		t.Errorf("the record was dropped inside the grace period")
	}

	// Past it, the record goes.
	c.now = func() time.Time { return t0.Add(staleAfter + time.Minute) }
	c.ObserveLive(nil)
	if c.Tracked() != 0 {
		t.Errorf("Tracked = %d after the grace period, want 0", c.Tracked())
	}
}

func TestALiveConnectionWithNoNewBytesAddsNothing(t *testing.T) {
	c := newCollector()

	// The snapshot sees 100 bytes.
	c.ObserveLive([]Live{{ID: "a", Route: "r", Instance: "i", BytesUp: 100}})
	c.Flush(t0)

	// The same totals again a moment later: the connection is still there, so the
	// interval reports it online, but none of those bytes belong to this interval.
	c.now = func() time.Time { return t0.Add(10 * time.Second) }
	c.ObserveLive([]Live{{ID: "a", Route: "r", Instance: "i", BytesUp: 100}})
	samples := c.Flush(t0.Add(10 * time.Second))
	if len(samples) != 1 {
		t.Fatalf("got %d samples, want 1: the connection is still online", len(samples))
	}
	if samples[0].BytesUp != 0 {
		t.Errorf("BytesUp = %d, want 0: the total was already counted", samples[0].BytesUp)
	}
	if samples[0].Online != 1 {
		t.Errorf("Online = %d, want 1", samples[0].Online)
	}
}
