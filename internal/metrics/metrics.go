// Package metrics turns what the data plane is doing into periodic samples.
//
// It exists because the live registry only knows about now. Without samples there
// is no way to answer "was this worse an hour ago", which is the question an
// operator actually asks when something feels wrong.
package metrics

import (
	"sync"
	"time"
)

// staleAfter is how long an in-flight record is kept after it was last seen live.
//
// It is a grace period, not a timeout on connections. A connection that ends reports
// through Observe from its own goroutine, and a sample tick can land in between: the
// snapshot no longer contains it while its final report has not arrived yet.
// Forgetting it in that window would make the next interval count its bytes a second
// time, so a record is only dropped once no report could still be coming.
const staleAfter = 10 * time.Minute

// idleFlushes is how many empty intervals a key keeps being reported for after
// its last activity.
//
// Without it, the last flush before everyone leaves would be the last row written,
// and a chart would show the line simply stop rather than fall to zero — but a
// route going quiet is exactly the event an operator wants to see. With it, the
// count is reported as zero for a while and then the key is forgotten, so an
// abandoned route does not write rows forever.
const idleFlushes = 6

// maxTrackedConnections bounds the in-flight table. Past this, stale records are
// dropped early — including, in the worst case, one whose report is still in flight,
// which would double-count it. Reaching this means far more connections are being
// held than the process should allow, and a slightly wrong byte count is a better
// outcome than unbounded memory.
const maxTrackedConnections = 16384

// Key identifies what a sample is about.
type Key struct {
	Route    string
	Instance string
}

// Sample is one interval's numbers for one route and instance.
//
// At is the start of the interval rather than when the sample was written, so that
// samples line up on a grid and a chart does not show jitter that only reflects when
// the process happened to flush.
type Sample struct {
	At          time.Time
	Key         Key
	Connections int64
	// Online and Players are the state at the end of the interval, not a sum.
	Online    int
	Players   int
	BytesUp   int64
	BytesDown int64
	Pings     int64
	Errors    int64
}

// Live is the part of an in-flight connection the collector needs.
type Live struct {
	ID        string
	Route     string
	Instance  string
	HasPlayer bool
	BytesUp   int64
	BytesDown int64
}

// Finished is the part of a completed connection the collector needs.
type Finished struct {
	ID       string
	Route    string
	Instance string
	// Result is the proxy's classification, and Intent its next-state value.
	Result string
	Intent int32
	// HasPlayer is whether a name was learned, which is false for a status ping.
	HasPlayer bool
	BytesUp   int64
	BytesDown int64
}

// countsAsPing reports whether the connection was a server list ping rather than a
// login. Next state 1 is status; 2 is login and 3 is the 1.20.5 transfer intent.
func (f Finished) countsAsPing() bool {
	return f.Intent == 1
}

// countsAsError reports whether the outcome is something that went wrong.
//
// Maintenance and a name refusal are deliberately not errors: both are states an
// operator configured on purpose, and counting them as failures would make the error
// line on a chart jump the moment maintenance was switched on.
func (f Finished) countsAsError() bool {
	switch f.Result {
	case "no_route", "no_backend", "error":
		return true
	default:
		return false
	}
}

// Collector accumulates what happens between samples.
//
// It is safe for concurrent use: the data plane records from many connection
// goroutines while a ticker flushes.
type Collector struct {
	mu sync.Mutex

	// seen holds the last byte totals observed for each in-flight connection.
	//
	// This is what keeps a long session honest. Recording a connection's bytes only
	// when it ends would put three hours of traffic into the single interval in which
	// the player happened to disconnect, which on a chart is a spike that never
	// occurred.
	seen map[string]byteTotals

	acc map[Key]*Sample
	// idle counts consecutive empty flushes per key, which is what retires a key that
	// has gone quiet.
	idle map[Key]int
	// order keeps the keys in the order they were first seen, so a flush produces
	// stable output for a given sequence of events rather than a map's order.
	order []Key

	now func() time.Time
}

type byteTotals struct {
	up   int64
	down int64
	// at is when the connection was last seen live or last reported, and decides
	// when the record may be forgotten.
	at time.Time
}

// New returns an empty collector.
func New() *Collector {
	return &Collector{
		seen: make(map[string]byteTotals),
		acc:  make(map[Key]*Sample),
		idle: make(map[Key]int),
		now:  time.Now,
	}
}

// accumulator returns the running sample for a key, creating it if needed.
func (c *Collector) accumulator(key Key) *Sample {
	sample, ok := c.acc[key]
	if !ok {
		sample = &Sample{Key: key}
		c.acc[key] = sample
		c.order = append(c.order, key)
	}
	return sample
}

// ObserveLive folds the in-flight connections into the current interval.
//
// It is expected to be called once per interval with every live connection. Calling
// it more often is harmless; calling it less often under-reports the peak.
func (c *Collector) ObserveLive(lives []Live) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()

	// Online counts are a snapshot, so they are replaced rather than added to.
	for _, key := range c.order {
		c.acc[key].Online = 0
		c.acc[key].Players = 0
	}

	stillLive := make(map[string]struct{}, len(lives))
	for _, live := range lives {
		key := Key{Route: live.Route, Instance: live.Instance}
		sample := c.accumulator(key)

		// Only the growth since the last observation counts now; the rest was
		// counted in earlier intervals.
		previous := c.seen[live.ID]
		if up := live.BytesUp - previous.up; up > 0 {
			sample.BytesUp += up
		}
		if down := live.BytesDown - previous.down; down > 0 {
			sample.BytesDown += down
		}
		c.seen[live.ID] = byteTotals{up: live.BytesUp, down: live.BytesDown, at: now}
		stillLive[live.ID] = struct{}{}

		sample.Online++
		if live.HasPlayer {
			sample.Players++
		}
	}

	c.forgetLocked(stillLive, now)
}

// forgetLocked drops records for connections that are gone and could no longer be
// about to report.
func (c *Collector) forgetLocked(stillLive map[string]struct{}, now time.Time) {
	over := len(c.seen) > maxTrackedConnections
	for id, totals := range c.seen {
		if _, live := stillLive[id]; live {
			continue
		}
		// A connection that ended reports through Observe, which removes its record.
		// One that is neither live nor reported has either already been handled or has
		// gone away without one; either way it is only safe to drop once no report
		// could still be in flight.
		if over || now.Sub(totals.at) > staleAfter {
			delete(c.seen, id)
		}
	}
}

// Observe folds a completed connection in.
func (c *Collector) Observe(finished Finished) {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := Key{Route: finished.Route, Instance: finished.Instance}
	sample := c.accumulator(key)

	if finished.countsAsPing() {
		sample.Pings++
	} else {
		sample.Connections++
	}
	if finished.countsAsError() {
		sample.Errors++
	}

	// Only the bytes not already counted while the connection was live. A connection
	// that never appeared in a live snapshot contributes all of them here.
	previous, seen := c.seen[finished.ID]
	if up := finished.BytesUp - previous.up; up > 0 {
		sample.BytesUp += up
	}
	if down := finished.BytesDown - previous.down; down > 0 {
		sample.BytesDown += down
	}
	if seen {
		delete(c.seen, finished.ID)
	}
}

// Flush returns the samples for the interval that just ended and starts a new one.
//
// The in-flight byte totals survive the flush: they are what the next interval's
// deltas are measured against.
func (c *Collector) Flush(at time.Time) []Sample {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := make([]Sample, 0, len(c.order))
	kept := c.order[:0]
	for _, key := range c.order {
		sample := c.acc[key]
		busy := sample.Connections != 0 || sample.BytesUp != 0 || sample.BytesDown != 0 ||
			sample.Pings != 0 || sample.Errors != 0 || sample.Online != 0

		if !busy {
			c.idle[key]++
			if c.idle[key] > idleFlushes {
				// Quiet long enough to stop reporting. Its absence now means "no traffic",
				// which is different from the zeroes already written for it.
				delete(c.acc, key)
				delete(c.idle, key)
				continue
			}
		} else {
			c.idle[key] = 0
		}

		out = append(out, Sample{
			At:          at,
			Key:         sample.Key,
			Connections: sample.Connections,
			Online:      sample.Online,
			Players:     sample.Players,
			BytesUp:     sample.BytesUp,
			BytesDown:   sample.BytesDown,
			Pings:       sample.Pings,
			Errors:      sample.Errors,
		})
		kept = append(kept, key)

		// The counters start again for the next interval; the online snapshot is
		// deliberately not reset here, because ObserveLive sets it and a key with
		// nothing live has to report zero.
		sample.Connections = 0
		sample.BytesUp = 0
		sample.BytesDown = 0
		sample.Pings = 0
		sample.Errors = 0
		sample.Online = 0
		sample.Players = 0
	}

	c.order = kept
	return out
}

// Tracked reports how many connection records are being kept, so a test can show the
// table does not grow without bound.
func (c *Collector) Tracked() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.seen)
}
