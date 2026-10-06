// Package router maps the hostname a player typed to a backend server.
package router

import (
	"fmt"
	"net"
	"sort"
	"strings"
	"sync/atomic"
)

// NormaliseHost folds the variations real clients produce into one comparison
// key.
//
// This is a single function on purpose: every lookup path must go through it, or
// the table silently fails to match. mc-router's HasRoute helper skipped its own
// normalisation, and the result was that a hostname spelled the way a client
// actually sends it would disconnect instead of being served a status response.
//
// The transformations, in order:
//
//   - Forge appends "\0FML3\0" and similar tokens to the address, and
//     infinity-filter appends "\\GUID\\IP". Only the text before the first
//     separator is the hostname the player asked for.
//   - DNS comparison is case-insensitive.
//   - A fully qualified name may carry the root-zone dot.
//
// SRV simplification is deliberately absent: this deployment uses A records, so
// the client sends the hostname the player typed, unredirected.
func NormaliseHost(raw string) string {
	host := raw
	if i := strings.IndexByte(host, 0); i >= 0 {
		host = host[:i]
	}
	if i := strings.IndexByte(host, '\\'); i >= 0 {
		host = host[:i]
	}
	host = strings.TrimSpace(host)
	host = strings.ToLower(host)
	host = strings.TrimSuffix(host, ".")
	return host
}

// IsIPLiteral reports whether a host is a bare address rather than a name. Port
// scanners connect to IPs; players type names, so the proxy treats the two
// differently when nothing matches.
func IsIPLiteral(host string) bool {
	return net.ParseIP(strings.Trim(host, "[]")) != nil
}

// Backend is one server that can serve a route.
type Backend struct {
	Address string `json:"address"`
}

// Route is a named destination reachable under one or more hostnames.
type Route struct {
	Name      string    `json:"name"`
	Hosts     []string  `json:"hosts"`
	Wildcards []string  `json:"wildcards"`
	Backends  []Backend `json:"backends"`
}

// wildcard is a pre-parsed "*.example.com" suffix rule.
type wildcard struct {
	suffix string // ".example.com"
	route  *Route
}

// Table is an immutable routing table.
//
// Replacement rather than mutation is what makes hot reload safe: connections
// already in flight keep the route they resolved, and new connections see the
// new table with no locking on the data path.
type Table struct {
	exact     map[string]*Route
	wildcards []wildcard // ordered longest suffix first
	byName    map[string]*Route
	rr        map[string]*atomic.Uint64
}

// NewTable validates routes and builds a lookup table.
func NewTable(routes []Route) (*Table, error) {
	t := &Table{
		exact:  make(map[string]*Route),
		byName: make(map[string]*Route),
		rr:     make(map[string]*atomic.Uint64),
	}

	// Copy each route, slices included. The table is meant to be immutable so
	// that swapping it on reload is safe while connections are in flight; a
	// shallow copy would leave the caller able to mutate a live route by
	// accident.
	stable := make([]*Route, 0, len(routes))
	for i := range routes {
		r := Route{
			Name:      routes[i].Name,
			Hosts:     append([]string(nil), routes[i].Hosts...),
			Wildcards: append([]string(nil), routes[i].Wildcards...),
			Backends:  append([]Backend(nil), routes[i].Backends...),
		}

		if strings.TrimSpace(r.Name) == "" {
			return nil, fmt.Errorf("router: route %d has no name", i+1)
		}
		if _, dup := t.byName[r.Name]; dup {
			return nil, fmt.Errorf("router: duplicate route name %q", r.Name)
		}
		if len(r.Backends) == 0 {
			return nil, fmt.Errorf("router: route %q has no backends", r.Name)
		}
		for j, b := range r.Backends {
			if _, _, err := net.SplitHostPort(b.Address); err != nil {
				return nil, fmt.Errorf("router: route %q backend %d %q is not host:port: %w",
					r.Name, j+1, b.Address, err)
			}
		}
		if len(r.Hosts) == 0 && len(r.Wildcards) == 0 {
			return nil, fmt.Errorf("router: route %q matches no hostname", r.Name)
		}

		ptr := &r
		stable = append(stable, ptr)
		t.byName[ptr.Name] = ptr
		t.rr[ptr.Name] = &atomic.Uint64{}
	}

	for _, r := range stable {
		for _, h := range r.Hosts {
			key := NormaliseHost(h)
			if key == "" {
				return nil, fmt.Errorf("router: route %q has an empty hostname", r.Name)
			}
			if IsIPLiteral(key) {
				return nil, fmt.Errorf("router: route %q host %q is an IP literal; "+
					"players must be given a hostname for host-based routing to work", r.Name, h)
			}
			if prev, dup := t.exact[key]; dup {
				return nil, fmt.Errorf("router: hostname %q is claimed by both route %q and route %q",
					key, prev.Name, r.Name)
			}
			t.exact[key] = r
		}

		for _, w := range r.Wildcards {
			suffix, err := parseWildcard(w)
			if err != nil {
				return nil, fmt.Errorf("router: route %q: %w", r.Name, err)
			}
			t.wildcards = append(t.wildcards, wildcard{suffix: suffix, route: r})
		}
	}

	// Longest suffix first, so "*.a.example.com" wins over "*.example.com"
	// regardless of configuration order.
	sort.SliceStable(t.wildcards, func(i, j int) bool {
		return len(t.wildcards[i].suffix) > len(t.wildcards[j].suffix)
	})

	return t, nil
}

// parseWildcard accepts "*.example.com" (and tolerates a bare ".example.com")
// and returns the ".example.com" suffix to match against.
func parseWildcard(pattern string) (string, error) {
	p := NormaliseHost(pattern)
	if p == "" {
		return "", fmt.Errorf("empty wildcard pattern")
	}
	if !strings.HasPrefix(p, "*") {
		return "", fmt.Errorf("wildcard %q must start with *. (use hosts for exact names)", pattern)
	}
	suffix := strings.TrimPrefix(p, "*")
	if !strings.HasPrefix(suffix, ".") || len(suffix) < 2 {
		return "", fmt.Errorf("wildcard %q must look like *.example.com", pattern)
	}
	return suffix, nil
}

// Match resolves a hostname to a route: exact names first, then the longest
// matching wildcard.
func (t *Table) Match(host string) (*Route, bool) {
	key := NormaliseHost(host)
	if r, ok := t.exact[key]; ok {
		return r, true
	}
	for _, w := range t.wildcards {
		// A wildcard must not match its own apex: "*.example.com" covers
		// "a.example.com" but not "example.com".
		if len(key) > len(w.suffix) && strings.HasSuffix(key, w.suffix) {
			return w.route, true
		}
	}
	return nil, false
}

// ByName resolves a route by its configured name, which is how a listener's
// default route is expressed.
func (t *Table) ByName(name string) (*Route, bool) {
	r, ok := t.byName[name]
	return r, ok
}

// Routes returns every route in a stable order.
func (t *Table) Routes() []*Route {
	out := make([]*Route, 0, len(t.byName))
	for _, r := range t.byName {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Pick chooses a backend for a route.
//
// Selection rotates so that a multi-backend route spreads load. It is not yet
// health-aware — that arrives with the health checker in M3, which is also what
// makes a multi-backend route safe rather than merely balanced.
func (t *Table) Pick(r *Route) Backend {
	if len(r.Backends) == 1 {
		return r.Backends[0]
	}
	counter := t.rr[r.Name]
	if counter == nil {
		// A route that did not come from NewTable (hand-built in a test).
		return r.Backends[0]
	}
	n := counter.Add(1) - 1
	return r.Backends[int(n%uint64(len(r.Backends)))]
}
