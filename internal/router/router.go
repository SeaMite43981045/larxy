// Package router maps the hostname a player typed to a backend server.
//
// The model has two entities. An Instance is a backend Minecraft server, named
// so that it can be managed on its own and re-addressed without editing every
// rule that uses it. A Route maps hostnames to the instances that may serve
// them. The panel manages both, which is why an instance is not merely an
// address buried inside a route.
package router

import (
	"fmt"
	"github.com/SeaMite43981045/larxy/internal/access"
	"net"
	"net/netip"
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

// ForwardingMode describes how the player's real address reaches the backend.
type ForwardingMode string

const (
	// ForwardNone leaves the backend seeing larxy's address.
	ForwardNone ForwardingMode = "none"
	// ForwardProxyV2 sends a PROXY protocol v2 header before the handshake.
	// Paper supports it natively; Fabric and Forge need a mod.
	ForwardProxyV2 ForwardingMode = "proxy_v2"
	// ForwardBungeeLegacy injects the address into the handshake's server
	// address field, the way BungeeCord does. Widely compatible, but the backend
	// must run with online-mode=false and therefore stops verifying accounts.
	ForwardBungeeLegacy ForwardingMode = "bungee_legacy"
)

// Valid reports whether the mode is one larxy knows.
func (m ForwardingMode) Valid() bool {
	switch m {
	case ForwardNone, ForwardProxyV2, ForwardBungeeLegacy:
		return true
	default:
		return false
	}
}

// Instance is a backend Minecraft server.
type Instance struct {
	Name    string `json:"name"`
	Address string `json:"address"`

	// Enabled is a pointer so that omitting it means "enabled". A plain bool
	// would silently disable every instance in a hand-written config file, and
	// the symptom — nothing routes — would look like a routing bug.
	Enabled *bool `json:"enabled"`
	Weight  int   `json:"weight"`

	// Forwarding is the real-IP strategy requested for this instance. Each
	// backend has its own answer because support differs by server software.
	Forwarding ForwardingMode `json:"forwarding"`

	// Maintenance and the two message fields are what a player sees when this
	// instance is deliberately out of service, or what replaces the backend's own
	// MOTD when an operator wants to rebrand the listing.
	Maintenance     bool   `json:"maintenance"`
	MaintenanceMOTD string `json:"maintenance_motd"`
	MOTDOverride    string `json:"motd_override"`
}

// IsEnabled reports whether the instance may receive new connections.
func (i *Instance) IsEnabled() bool { return i.Enabled == nil || *i.Enabled }

// Route maps hostnames to the instances that can serve them.
type Route struct {
	Name      string   `json:"name"`
	Hosts     []string `json:"hosts"`
	Wildcards []string `json:"wildcards"`

	// Instances are instance names, not addresses, so that a backend can be
	// re-addressed or renamed without touching every route that references it.
	Instances []string `json:"instances"`

	// LB is the selection policy across several instances. Empty and
	// "round_robin" are equivalent today; health-aware selection arrives with the
	// health checker.
	LB string `json:"lb"`

	// Access narrows who may use this route, on top of the global rules.
	//
	// Both layers have to admit a connection: a global allow does not override a
	// route deny, and a route allow does not override a global deny. The route
	// layer can only narrow, which is what makes it comprehensible — reading the
	// route tells you who can reach it without also having to read the global list.
	Access access.Rules `json:"access"`

	// rules is Access, compiled once when the table is built rather than parsed on
	// every connection.
	rules *access.RuleSet
}

// AllowsAddress reports whether the route's own rules admit an address.
func (r *Route) AllowsAddress(addr netip.Addr) access.Decision {
	return r.rules.AllowAddress(addr)
}

// AllowsName reports whether the route's own rules admit a player name.
func (r *Route) AllowsName(name string) access.Decision {
	return r.rules.AllowName(name)
}

// HasNameRules reports whether this route could refuse a player by name, which is
// what tells the data plane it must read a login start before dialling.
func (r *Route) HasNameRules() bool {
	return r.rules.HasNameRules()
}

// LBPolicy is how a route chooses among its instances.
type LBPolicy string

const (
	// LBRoundRobin spreads connections in proportion to each instance's weight.
	// It is the only policy, and the empty string means it: a route that says
	// nothing gets the sensible behaviour rather than an error.
	LBRoundRobin LBPolicy = "round_robin"
)

// LBPolicy resolves the route's policy, treating empty as the default.
func (r *Route) LBPolicy() LBPolicy {
	if r.LB == "" {
		return LBRoundRobin
	}
	return LBPolicy(r.LB)
}

// Valid reports whether larxy knows this policy.
//
// A policy that is stored but not implemented is worse than a rejected one: the
// operator believes they configured least-connections and gets round-robin, with
// nothing anywhere saying so.
func (p LBPolicy) Valid() bool {
	return p == LBRoundRobin
}

// wildcard is a pre-parsed "*.example.com" suffix rule.
type wildcard struct {
	suffix string // ".example.com"
	route  *Route
}

// Table is an immutable routing table.
//
// Replacement rather than mutation is what makes hot reload safe: connections
// already in flight keep the instance they resolved, and new connections see the
// new table with no locking on the data path.
type Table struct {
	exact     map[string]*Route
	wildcards []wildcard // ordered longest suffix first
	byName    map[string]*Route

	instances     map[string]*Instance
	instanceOrder []*Instance

	rr map[string]*atomic.Uint64
}

// NewTable validates instances and routes, then builds a lookup table.
func NewTable(instances []Instance, routes []Route) (*Table, error) {
	t := &Table{
		exact:     make(map[string]*Route),
		byName:    make(map[string]*Route),
		instances: make(map[string]*Instance),
		rr:        make(map[string]*atomic.Uint64),
	}

	// Copy everything: the table is meant to be immutable so that swapping it on
	// reload is safe while connections are in flight. A shallow copy would leave
	// the caller able to mutate a live instance by accident.
	for i := range instances {
		src := instances[i]
		inst := Instance{
			Name:            src.Name,
			Address:         src.Address,
			Weight:          src.Weight,
			Forwarding:      src.Forwarding,
			Maintenance:     src.Maintenance,
			MaintenanceMOTD: src.MaintenanceMOTD,
			MOTDOverride:    src.MOTDOverride,
		}
		if src.Enabled != nil {
			v := *src.Enabled
			inst.Enabled = &v
		}

		if strings.TrimSpace(inst.Name) == "" {
			return nil, fmt.Errorf("router: instance %d has no name", i+1)
		}
		if _, dup := t.instances[inst.Name]; dup {
			return nil, fmt.Errorf("router: duplicate instance name %q", inst.Name)
		}
		if _, _, err := net.SplitHostPort(inst.Address); err != nil {
			return nil, fmt.Errorf("router: instance %q address %q is not host:port: %w",
				inst.Name, inst.Address, err)
		}
		if inst.Weight < 0 {
			return nil, fmt.Errorf("router: instance %q weight must not be negative", inst.Name)
		}
		if inst.Weight > MaxInstanceWeight {
			return nil, fmt.Errorf("router: instance %q weight %d is above the maximum of %d",
				inst.Name, inst.Weight, MaxInstanceWeight)
		}
		if inst.Forwarding == "" {
			inst.Forwarding = ForwardNone
		}
		if !inst.Forwarding.Valid() {
			return nil, fmt.Errorf("router: instance %q has unknown forwarding mode %q",
				inst.Name, inst.Forwarding)
		}

		ptr := &inst
		t.instances[ptr.Name] = ptr
		t.instanceOrder = append(t.instanceOrder, ptr)
	}

	for i := range routes {
		src := routes[i]
		r := Route{
			Name:      src.Name,
			Hosts:     append([]string(nil), src.Hosts...),
			Wildcards: append([]string(nil), src.Wildcards...),
			Instances: append([]string(nil), src.Instances...),
			LB:        src.LB,
			Access: access.Rules{
				AllowIPs:   append([]string(nil), src.Access.AllowIPs...),
				DenyIPs:    append([]string(nil), src.Access.DenyIPs...),
				AllowNames: append([]string(nil), src.Access.AllowNames...),
				DenyNames:  append([]string(nil), src.Access.DenyNames...),
			},
		}

		// Compiled here, so an unparseable rule is a configuration error rather than a
		// surprise on the connection it was meant to decide.
		rules, err := access.CompileRules(r.Access)
		if err != nil {
			return nil, fmt.Errorf("router: route %q access rules: %w", src.Name, err)
		}
		r.rules = rules

		if strings.TrimSpace(r.Name) == "" {
			return nil, fmt.Errorf("router: route %d has no name", i+1)
		}
		if _, dup := t.byName[r.Name]; dup {
			return nil, fmt.Errorf("router: duplicate route name %q", r.Name)
		}
		if !r.LBPolicy().Valid() {
			return nil, fmt.Errorf("router: route %q has unknown load balancing policy %q",
				r.Name, r.LB)
		}
		if len(r.Instances) == 0 {
			return nil, fmt.Errorf("router: route %q has no instances", r.Name)
		}
		for _, name := range r.Instances {
			if _, ok := t.instances[name]; !ok {
				return nil, fmt.Errorf("router: route %q references unknown instance %q", r.Name, name)
			}
		}
		if len(r.Hosts) == 0 && len(r.Wildcards) == 0 {
			return nil, fmt.Errorf("router: route %q matches no hostname", r.Name)
		}

		ptr := &r
		t.byName[ptr.Name] = ptr
		t.rr[ptr.Name] = &atomic.Uint64{}
	}

	// Host and wildcard indices are built after every route exists, so a
	// duplicate hostname is reported regardless of ordering.
	for _, r := range t.byName {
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

	sort.SliceStable(t.instanceOrder, func(i, j int) bool {
		return t.instanceOrder[i].Name < t.instanceOrder[j].Name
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

// Instance resolves an instance by name.
func (t *Table) Instance(name string) (*Instance, bool) {
	in, ok := t.instances[name]
	return in, ok
}

// Instances returns every instance, ordered by name.
func (t *Table) Instances() []*Instance {
	return append([]*Instance(nil), t.instanceOrder...)
}

// RouteInstances resolves a route's instance names to instances, skipping any
// that are disabled so that a paused backend stops receiving players.
func (t *Table) RouteInstances(r *Route) []*Instance {
	out := make([]*Instance, 0, len(r.Instances))
	for _, name := range r.Instances {
		in, ok := t.instances[name]
		if !ok || !in.IsEnabled() {
			continue
		}
		out = append(out, in)
	}
	return out
}

// Pick chooses an instance for a route, rotating so that a multi-instance route
// spreads load. Returns false when every instance of the route is disabled.
func (t *Table) Pick(r *Route) (*Instance, bool) {
	return t.PickHealthy(r, nil)
}

// PickHealthy chooses among the instances a predicate accepts, falling back to
// none when it accepts nothing.

// It shares Pick's rotation counter rather than keeping its own, so a route whose
// set of usable instances changes does not restart its rotation and hammer the
// first candidate each time.
//
// A nil predicate accepts everything, which is what makes this the same
// operation as Pick.
func (t *Table) PickHealthy(r *Route, keep func(*Instance) bool) (*Instance, bool) {
	candidates := t.RouteInstances(r)
	if keep != nil {
		filtered := make([]*Instance, 0, len(candidates))
		for _, in := range candidates {
			if keep(in) {
				filtered = append(filtered, in)
			}
		}
		candidates = filtered
	}

	if len(candidates) == 0 {
		return nil, false
	}
	if len(candidates) == 1 {
		return candidates[0], true
	}
	counter := t.rr[r.Name]
	if counter == nil {
		return candidates[0], true
	}
	return weightedPick(candidates, counter.Add(1)-1), true
}

// MaxInstanceWeight bounds an instance's weight.
//
// Selection walks the candidates accumulating their weights, so the bound keeps
// the arithmetic small and stops a typo like 100000 from making one instance take
// every connection on a route that was meant to share them.
const MaxInstanceWeight = 1000

// effectiveWeight is the weight selection uses.
//
// A weight below one counts as one rather than as an exclusion. Taking a backend
// out of rotation is what the enabled switch is for; a second way to do it would
// mean a route that appears to have capacity while quietly receiving nothing.
func effectiveWeight(in *Instance) int {
	if in.Weight < 1 {
		return 1
	}
	return in.Weight
}

// weightedPick returns the instance holding the nth slot of a weighted rotation.
//
// Over a full turn each instance receives exactly its share. The spread within a
// turn is not the smoothest possible — weights 1 and 3 give A B B B, so the
// heavier instance takes three consecutive connections rather than being
// interleaved. For routing players that is the right trade: the totals are exact
// and there is no per-route state to rebuild every time the healthy set changes.
//
// When every weight is equal this is plain round-robin, which is what a route that
// never touched the field gets.
func weightedPick(candidates []*Instance, n uint64) *Instance {
	total := 0
	for _, in := range candidates {
		total += effectiveWeight(in)
	}
	if total <= 0 {
		return candidates[0]
	}

	// Walk the cumulative weights: the instance whose span contains the position
	// owns this turn.
	position := int(n % uint64(total))
	for _, in := range candidates {
		position -= effectiveWeight(in)
		if position < 0 {
			return in
		}
	}
	// Unreachable: the position is below the sum of the weights.
	return candidates[len(candidates)-1]
}
