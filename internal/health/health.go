// Package health probes backend instances so the panel can show whether they are
// reachable and how quickly.
//
// The probe is the same server list ping a player's client performs, which is
// deliberate: it exercises the path a player would take, including the backend's
// own protocol handling, rather than merely proving that a TCP port accepts a
// connection. It also costs nothing extra to collect the backend's self-reported
// version, MOTD and player count while doing so.
package health

import (
	"context"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/SeaMite43981045/larxy/internal/mcproto"
	"github.com/SeaMite43981045/larxy/internal/router"
)

// Defaults for the checker. Ten seconds is frequent enough that the panel is
// current, and infrequent enough that a handful of instances cost nothing.
const (
	DefaultInterval = 10 * time.Second
	DefaultTimeout  = 3 * time.Second
	// probeConcurrency bounds how many instances are dialled at once, so a list
	// of servers does not turn every tick into a burst.
	probeConcurrency = 4
)

// Result is the outcome of the most recent probe of one instance.
type Result struct {
	// CheckedAt is the zero time until the first probe finishes. A caller must
	// treat that as "unknown" rather than "healthy": assuming a backend is fine
	// because nobody has looked yet is how a broken server looks healthy.
	CheckedAt time.Time `json:"checked_at"`

	Healthy   bool   `json:"healthy"`
	LatencyMS int    `json:"latency_ms"`
	Error     string `json:"error,omitempty"`

	// What the backend says about itself.
	Version    string `json:"version,omitempty"`
	MOTD       string `json:"motd,omitempty"`
	Players    int    `json:"players"`
	MaxPlayers int    `json:"max_players"`

	// Protocol is the backend's protocol number, which is worth surfacing: a
	// mismatch with the client explains a whole class of "cannot join" reports.
	Protocol int32 `json:"protocol"`
}

// Known reports whether a probe has run yet.
func (r Result) Known() bool { return !r.CheckedAt.IsZero() }

// Options configures a Checker.
type Options struct {
	// Instances returns the instances to probe. It is a function so the checker
	// sees configuration changes without being restarted.
	Instances func() []*router.Instance
	Logger    *slog.Logger
	Interval  time.Duration
	Timeout   time.Duration
}

// Checker probes instances on an interval and remembers the last result.
type Checker struct {
	instances func() []*router.Instance
	logger    *slog.Logger
	interval  time.Duration
	timeout   time.Duration

	mu      sync.RWMutex
	results map[string]Result
}

// New builds a checker.
func New(opts Options) *Checker {
	c := &Checker{
		instances: opts.Instances,
		logger:    opts.Logger,
		interval:  opts.Interval,
		timeout:   opts.Timeout,
		results:   make(map[string]Result),
	}
	if c.interval <= 0 {
		c.interval = DefaultInterval
	}
	if c.timeout <= 0 {
		c.timeout = DefaultTimeout
	}
	return c
}

// Run probes immediately and then on every tick, until the context is cancelled.
// Probing immediately matters: a panel opened a second after start should not
// show every backend as unknown for a full interval.
func (c *Checker) Run(ctx context.Context) {
	for {
		c.probeAll(ctx)

		select {
		case <-ctx.Done():
			return
		case <-time.After(c.interval):
		}
	}
}

func (c *Checker) probeAll(ctx context.Context) {
	if c.instances == nil {
		return
	}
	instances := c.instances()

	// Only enabled instances are probed, and only they keep a result.
	//
	// Probing a disabled one produced the worst kind of panel: a green dot, a version
	// and a player count for a backend that routing skips entirely. An operator
	// looking at "healthy" while every player is told there is no backend has been
	// misled by their own dashboard. A disabled instance is not a backend that is
	// down; it is one that is not in rotation, and the panel now says exactly that.
	//
	// Pruning the result at the same time means a backend that is disabled stops
	// showing a stale latency figure as well.
	live := make(map[string]struct{}, len(instances))
	for _, in := range instances {
		if !in.IsEnabled() {
			continue
		}
		live[in.Name] = struct{}{}
	}
	c.mu.Lock()
	for name := range c.results {
		if _, ok := live[name]; !ok {
			delete(c.results, name)
		}
	}
	c.mu.Unlock()

	sem := make(chan struct{}, probeConcurrency)
	var wg sync.WaitGroup

	for _, in := range instances {
		if !in.IsEnabled() {
			continue
		}
		wg.Add(1)
		go func(in *router.Instance) {
			defer wg.Done()

			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			res := Probe(ctx, in.Address, c.timeout)

			c.mu.Lock()
			c.results[in.Name] = res
			c.mu.Unlock()

			// Only failures are logged. A healthy backend every ten seconds would
			// otherwise fill the log with nothing.
			if !res.Healthy && res.Error != "" {
				c.logger.Debug("instance probe failed",
					"instance", in.Name, "address", in.Address, "error", res.Error)
			}
		}(in)
	}

	wg.Wait()
}

// Snapshot returns the last result per instance, keyed by instance name.
// Instances that have not been probed yet are absent.
func (c *Checker) Snapshot() map[string]Result {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := make(map[string]Result, len(c.results))
	for name, res := range c.results {
		out[name] = res
	}
	return out
}

// Result returns the last result for one instance.
func (c *Checker) Result(name string) (Result, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	res, ok := c.results[name]
	return res, ok
}

// Probe runs one server list ping against an address.
//
// It is exported so the panel can offer "check now" without waiting for the next
// tick, and so tests can drive it directly.
func Probe(ctx context.Context, address string, timeout time.Duration) Result {
	started := time.Now()
	res := Result{CheckedAt: started}

	host, port, err := net.SplitHostPort(address)
	if err != nil {
		res.Error = "address is not host:port: " + err.Error()
		return res
	}
	portNum, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		res.Error = "address has a non-numeric port: " + err.Error()
		return res
	}

	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer conn.Close()

	// A single deadline covers the whole exchange; the health checker must never
	// hold a connection open waiting for a backend that has stopped answering.
	deadline := started.Add(timeout)
	if err := conn.SetDeadline(deadline); err != nil {
		res.Error = err.Error()
		return res
	}

	// Protocol -1 is the documented "just asking" value, so the checker does not
	// need to know which Minecraft version the backend runs.
	if _, err := conn.Write(mcproto.EncodeHandshake(-1, host, uint16(portNum), mcproto.StateStatus)); err != nil {
		res.Error = err.Error()
		return res
	}
	if _, err := conn.Write(mcproto.EncodeStatusRequest()); err != nil {
		res.Error = err.Error()
		return res
	}

	frame, err := mcproto.NewFrameReader(conn).ReadFrame()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	doc, err := mcproto.DecodeStatusResponse(frame)
	if err != nil {
		res.Error = err.Error()
		return res
	}

	res.Healthy = true
	res.LatencyMS = int(time.Since(started).Milliseconds())
	res.Version = doc.Version.Name
	res.Protocol = doc.Version.Protocol
	res.MOTD = mcproto.MOTDText(doc.Description)
	if doc.Players != nil {
		res.Players = doc.Players.Online
		res.MaxPlayers = doc.Players.Max
	}
	return res
}
