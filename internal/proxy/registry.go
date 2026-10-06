package proxy

import (
	"io"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// LiveConn is an in-flight connection as the panel sees it.
type LiveConn struct {
	ID         string `json:"id"`
	ClientAddr string `json:"client_addr"`
	Host       string `json:"host"`
	RawHost    string `json:"raw_host"`
	Route      string `json:"route"`
	Instance   string `json:"instance"`
	Backend    string `json:"backend"`
	// PlayerName is empty until the login start has been parsed, and stays empty
	// for a server list ping, which has no player.
	PlayerName      string    `json:"player_name"`
	Protocol        int32     `json:"protocol"`
	Intent          int32     `json:"intent"`
	StartedAt       time.Time `json:"started_at"`
	DurationSeconds float64   `json:"duration_seconds"`
	BytesUp         int64     `json:"bytes_up"`
	BytesDown       int64     `json:"bytes_down"`
}

// connState is the mutable record behind a LiveConn.
//
// The byte counters are atomics because the copy loops touch them once per chunk
// on the hot path. Everything else is written a handful of times per connection
// and is guarded by the registry mutex, so a snapshot never observes a torn
// value.
type connState struct {
	id         string
	clientAddr string
	host       string
	rawHost    string
	route      string
	instance   string
	backend    string
	playerName string
	protocol   int32
	intent     int32
	startedAt  time.Time

	bytesUp   atomic.Int64
	bytesDown atomic.Int64
}

// Registry tracks in-flight connections.
//
// The data plane writes it and the panel reads it. Keeping it here rather than
// in the API package means connection handling stays unaware of who consumes the
// data, and the panel cannot reach into a live connection.
type Registry struct {
	mu     sync.Mutex
	seq    uint64
	states map[string]*connState
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{states: make(map[string]*connState)}
}

// Tracked is a handle to one registered connection.
type Tracked struct {
	reg *Registry
	st  *connState
}

// ID is the connection's identity, which is stable for its lifetime.
func (t *Tracked) ID() string { return t.st.id }

// Track registers a connection. Release must be called when it ends.
func (r *Registry) Track(clientAddr, host, rawHost string, protocol, intent int32) *Tracked {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.seq++
	st := &connState{
		id:         formatConnID(r.seq),
		clientAddr: clientAddr,
		host:       host,
		rawHost:    rawHost,
		protocol:   protocol,
		intent:     intent,
		startedAt:  time.Now(),
	}
	r.states[st.id] = st
	return &Tracked{reg: r, st: st}
}

func formatConnID(seq uint64) string {
	// Short and stable; the panel only uses it as a React-style key and to
	// correlate a row with a log line.
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	if seq == 0 {
		return "0"
	}
	var buf [13]byte
	i := len(buf)
	for seq > 0 {
		i--
		buf[i] = digits[seq%36]
		seq /= 36
	}
	return string(buf[i:])
}

// SetRoute records where the connection was sent. Called once, after routing.
func (t *Tracked) SetRoute(route, instance, backend string) {
	if t == nil {
		return
	}
	t.reg.mu.Lock()
	defer t.reg.mu.Unlock()
	t.st.route = route
	t.st.instance = instance
	t.st.backend = backend
}

// SetPlayer records the player's name once the login start has been parsed.
func (t *Tracked) SetPlayer(name string) {
	if t == nil {
		return
	}
	t.reg.mu.Lock()
	defer t.reg.mu.Unlock()
	t.st.playerName = name
}

// UpWriter and DownWriter wrap a writer so that transferred bytes are counted
// while the copy runs, which is what makes the panel's live figures live.
func (t *Tracked) UpWriter(w io.Writer) io.Writer {
	return countingWriter{w: w, n: &t.st.bytesUp}
}

// DownWriter counts bytes flowing from the backend to the player.
func (t *Tracked) DownWriter(w io.Writer) io.Writer {
	return countingWriter{w: w, n: &t.st.bytesDown}
}

// Release removes the connection from the registry.
func (t *Tracked) Release() {
	if t == nil {
		return
	}
	t.reg.mu.Lock()
	defer t.reg.mu.Unlock()
	delete(t.reg.states, t.st.id)
}

// Snapshot returns every in-flight connection, oldest first.
func (r *Registry) Snapshot(now time.Time) []LiveConn {
	r.mu.Lock()
	out := make([]LiveConn, 0, len(r.states))
	for _, st := range r.states {
		out = append(out, LiveConn{
			ID:              st.id,
			ClientAddr:      st.clientAddr,
			Host:            st.host,
			RawHost:         st.rawHost,
			Route:           st.route,
			Instance:        st.instance,
			Backend:         st.backend,
			PlayerName:      st.playerName,
			Protocol:        st.protocol,
			Intent:          st.intent,
			StartedAt:       st.startedAt,
			DurationSeconds: now.Sub(st.startedAt).Seconds(),
			BytesUp:         st.bytesUp.Load(),
			BytesDown:       st.bytesDown.Load(),
		})
	}
	r.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].StartedAt.Before(out[j].StartedAt)
	})
	return out
}

// Totals summarises the registry without building a slice of connections.
type Totals struct {
	Connections int
	// Players counts connections that have identified a player. A server list
	// ping never has one, and a connection that has not reached its login start
	// yet does not either.
	Players   int
	BytesUp   int64
	BytesDown int64
}

// Totals returns the current aggregate figures.
func (r *Registry) Totals() Totals {
	r.mu.Lock()
	defer r.mu.Unlock()

	var t Totals
	t.Connections = len(r.states)
	for _, st := range r.states {
		if st.playerName != "" {
			t.Players++
		}
		t.BytesUp += st.bytesUp.Load()
		t.BytesDown += st.bytesDown.Load()
	}
	return t
}

// countingWriter adds every written byte to a counter.
type countingWriter struct {
	w io.Writer
	n *atomic.Int64
}

func (c countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 {
		c.n.Add(int64(n))
	}
	return n, err
}
