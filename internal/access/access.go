// Package access decides whether a connection is allowed to proceed.
//
// It exists because of a specific failure in the proxy this replaces: a single
// global token bucket that delayed accepts and never refused anything. One client
// could drain the shared budget and slow every other player down with it. The
// rules here are per-address, and a refusal is immediate rather than a delay.
package access

import (
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// maxTrackedAddresses bounds the per-address state. Past this, addresses are
// forgotten by age; if even that cannot free room, new addresses are refused.
// Remembering every address that ever connects is how a proxy is made to run out
// of memory by someone who never authenticates.
const maxTrackedAddresses = 8192

// Policy is the connection policy: address rules, rate limits and connection caps.
//
// It is safe for concurrent use.
type Policy struct {
	allow []netip.Prefix
	deny  []netip.Prefix

	// Player names, matched case-insensitively. Minecraft treats names as
	// case-insensitive for uniqueness, so a rule that was case-sensitive would
	// admit "notch" while the server considered it the same account as "Notch".
	allowNames map[string]struct{}
	denyNames  map[string]struct{}
	// denyMessage is what a refused player is told.
	denyMessage string

	perSecond float64
	burst     float64

	globalPerSecond float64
	globalBurst     float64

	maxConnections      int
	maxConnectionsPerIP int

	banAfterStrikes int
	banFor          time.Duration

	now func() time.Time

	mu     sync.Mutex
	states map[netip.Addr]*state
	global bucket
	// total counts admitted connections that have not been released.
	total int
}

// state is everything remembered about one address.
//
// The token bucket is embedded rather than held beside the state so that a pointer
// to it is a pointer into the stored struct. Returning it by value would give the
// refill a copy to modify, and the per-address limit would silently never consume
// anything.
type state struct {
	bucket
	conns      int
	strikes    int
	bannedTill time.Time
}

// bucket is a token bucket, valued in connections and refilled by elapsed time.
type bucket struct {
	tokens     float64
	lastRefill time.Time
}

// Options mirrors the configuration, with the same zero-means-disabled reading.
type Options struct {
	Allow []string
	Deny  []string

	PerSecond float64
	Burst     int

	GlobalPerSecond float64
	GlobalBurst     int

	MaxConnections      int
	MaxConnectionsPerIP int

	BanAfterStrikes int
	BanMinutes      int

	// AllowNames and DenyNames are player names. As with addresses, the allow
	// list wins: a name on both is allowed.
	AllowNames []string
	DenyNames  []string
	// DenyMessage is shown to a player whose name is refused. It has a default
	// because an empty disconnect reason leaves the player with a protocol error
	// rather than an explanation.
	DenyMessage string
}

// New builds a policy, rejecting configuration that cannot mean anything.
func New(opts Options, now func() time.Time) (*Policy, error) {
	if now == nil {
		now = time.Now
	}
	p := &Policy{
		perSecond:           opts.PerSecond,
		burst:               float64(opts.Burst),
		globalPerSecond:     opts.GlobalPerSecond,
		globalBurst:         float64(opts.GlobalBurst),
		maxConnections:      opts.MaxConnections,
		maxConnectionsPerIP: opts.MaxConnectionsPerIP,
		banAfterStrikes:     opts.BanAfterStrikes,
		banFor:              time.Duration(opts.BanMinutes) * time.Minute,
		now:                 now,
		states:              make(map[netip.Addr]*state),
	}

	var err error
	if p.allow, err = parsePrefixes("access.allow", opts.Allow); err != nil {
		return nil, err
	}
	if p.deny, err = parsePrefixes("access.deny", opts.Deny); err != nil {
		return nil, err
	}

	// A rate without a burst would admit one connection and then refuse forever,
	// which is never what someone means by setting it.
	if p.perSecond > 0 && p.burst < 1 {
		return nil, fmt.Errorf("access: per_second is set but burst is %g; it must be at least 1", p.burst)
	}
	if p.globalPerSecond > 0 && p.globalBurst < 1 {
		return nil, fmt.Errorf("access: global_per_second is set but global_burst is %g; it must be at least 1", p.globalBurst)
	}
	if p.perSecond < 0 || p.globalPerSecond < 0 {
		return nil, fmt.Errorf("access: a rate limit cannot be negative")
	}
	if p.maxConnections < 0 || p.maxConnectionsPerIP < 0 {
		return nil, fmt.Errorf("access: a connection cap cannot be negative")
	}
	if p.banAfterStrikes < 0 || p.banFor < 0 {
		return nil, fmt.Errorf("access: the ban settings cannot be negative")
	}
	if p.banAfterStrikes > 0 && p.banFor <= 0 {
		return nil, fmt.Errorf("access: ban_after_strikes is set but ban_minutes is 0, so a ban would expire at once")
	}

	p.allowNames = nameSet(opts.AllowNames)
	p.denyNames = nameSet(opts.DenyNames)
	p.denyMessage = strings.TrimSpace(opts.DenyMessage)
	if p.denyMessage == "" {
		p.denyMessage = defaultDenyMessage
	}

	p.global.tokens = p.globalBurst
	p.global.lastRefill = now()
	return p, nil
}

// defaultDenyMessage is what a refused player is told when nothing is configured.
const defaultDenyMessage = "You are not allowed on this server."

// nameSet folds names for case-insensitive lookup.
func nameSet(names []string) map[string]struct{} {
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(names))
	for _, name := range names {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		out[strings.ToLower(trimmed)] = struct{}{}
	}
	return out
}

// HasNameRules reports whether a player name could be refused, which is what
// tells the data plane whether it must read a login start before dialling a
// backend.
func (p *Policy) HasNameRules() bool {
	return len(p.allowNames) > 0 || len(p.denyNames) > 0
}

// DenyMessage is the reason a refused player is given.
func (p *Policy) DenyMessage() string {
	if p == nil || p.denyMessage == "" {
		return defaultDenyMessage
	}
	return p.denyMessage
}

// AllowName decides whether a player may join.
//
// It is a separate question from Allow and is asked later, because a name is only
// known once the login start has arrived — which is after the handshake the address
// rules are applied at.
//
// The allow list wins over the deny list, as it does for addresses.
func (p *Policy) AllowName(name string) Decision {
	if p == nil {
		return Decision{Allowed: true}
	}
	key := strings.ToLower(name)

	if len(p.allowNames) > 0 {
		if _, ok := p.allowNames[key]; ok {
			return Decision{Allowed: true}
		}
		// With an allow list configured, a name that is not on it is refused. That
		// is the only reading of an allow list that means anything.
		return Decision{Allowed: false, Reason: "the player name is not on the allow list"}
	}
	if _, ok := p.denyNames[key]; ok {
		return Decision{Allowed: false, Reason: "the player name is on the deny list"}
	}
	return Decision{Allowed: true}
}

func parsePrefixes(field string, values []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		// A bare address is a single-host prefix, which is the only reading of
		// "1.2.3.4" that makes sense in a list of ranges.
		if !strings.Contains(value, "/") {
			addr, err := netip.ParseAddr(value)
			if err != nil {
				return nil, fmt.Errorf("%s: %q is neither an IP address nor a CIDR block", field, raw)
			}
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a CIDR block", field, raw)
		}
		out = append(out, prefix.Masked())
	}
	return out, nil
}

// Decision is the outcome of asking whether a connection may proceed.
type Decision struct {
	Allowed bool
	// Reason explains a refusal, or an exemption, for the log line.
	Reason string
}

func contains(prefixes []netip.Prefix, addr netip.Addr) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// Allow decides whether a connection from addr may proceed, and counts it if so.
//
// Release must be called for every allowed connection, or the connection caps fill
// with connections that have ended.
func (p *Policy) Allow(addr netip.Addr) Decision {
	// Unmapping keeps an IPv4-in-IPv6 address matching IPv4 rules, which is
	// otherwise a quiet way past a deny entry.
	addr = addr.Unmap()

	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	st, ok := p.stateFor(addr, now)
	if !ok {
		return Decision{Allowed: false, Reason: "too many distinct addresses are being tracked"}
	}

	// The allow list is checked first and exempts the address from everything
	// below, which is the point of listing your own monitoring or a trusted
	// upstream. It also means an address on both lists is allowed: the lists are
	// not a tie-break, and the allow list wins.
	if contains(p.allow, addr) {
		st.conns++
		p.total++
		return Decision{Allowed: true, Reason: "exempt from limits by an allow rule"}
	}
	if contains(p.deny, addr) {
		return Decision{Allowed: false, Reason: "refused by an address rule"}
	}

	if !st.bannedTill.IsZero() {
		if now.Before(st.bannedTill) {
			return Decision{Allowed: false, Reason: "temporarily banned after repeated refusals"}
		}
		st.bannedTill = time.Time{}
		st.strikes = 0
	}

	// Rate limits refuse rather than wait: a delay would let a flood set the pace
	// for everyone behind it.
	if p.globalPerSecond > 0 && !refillAndTake(&p.global, p.globalPerSecond, p.globalBurst, now) {
		return p.strikeLocked(st, now, "the global connection rate limit was reached")
	}
	if p.perSecond > 0 && !refillAndTake(&st.bucket, p.perSecond, p.burst, now) {
		return p.strikeLocked(st, now, "this address is connecting faster than its limit")
	}

	if p.maxConnections > 0 && p.total >= p.maxConnections {
		return p.strikeLocked(st, now, "the server is at its connection limit")
	}
	if p.maxConnectionsPerIP > 0 && st.conns >= p.maxConnectionsPerIP {
		return p.strikeLocked(st, now, "this address is at its connection limit")
	}

	st.conns++
	p.total++
	return Decision{Allowed: true}
}

// strikeLocked records a refusal, banning the address once it has collected enough.
//
// Only rate and connection refusals count. An address refused by a rule is refused
// every time anyway, and counting those would make the ban list track the deny list
// for no benefit.
func (p *Policy) strikeLocked(st *state, now time.Time, reason string) Decision {
	if p.banAfterStrikes <= 0 {
		return Decision{Allowed: false, Reason: reason}
	}
	st.strikes++
	if st.strikes < p.banAfterStrikes {
		return Decision{Allowed: false, Reason: reason}
	}
	st.bannedTill = now.Add(p.banFor)
	st.strikes = 0
	return Decision{Allowed: false, Reason: reason + "; banned for " + p.banFor.String()}
}

// stateFor returns the state for an address, making room for it if the table is
// full. The boolean is false only when no room could be made.
func (p *Policy) stateFor(addr netip.Addr, now time.Time) (*state, bool) {
	if st, ok := p.states[addr]; ok {
		return st, true
	}
	if len(p.states) >= maxTrackedAddresses {
		p.evictLocked(now)
		if len(p.states) >= maxTrackedAddresses {
			// Every tracked address is connected or banned. Refusing a new one is
			// the honest answer: the alternative is unbounded memory growth driven
			// by whoever is connecting.
			return nil, false
		}
	}
	st := &state{bucket: bucket{tokens: p.burst, lastRefill: now}}
	p.states[addr] = st
	return st, true
}

// evictLocked forgets idle addresses until the table is under its bound.
//
// Only addresses with nothing connected, no strikes and no active ban are
// candidates: their absence is indistinguishable from a fresh entry apart from a
// full token bucket, so a quiet address that returns simply starts with its burst
// available again.
//
// The eviction order is deliberately unspecified rather than oldest-first. Ordering
// by age means sorting on the accept path, in the one situation where the accept
// path is already under pressure — and the only cost of forgetting a
// recently-active address instead of an old one is that its bucket refills.
func (p *Policy) evictLocked(now time.Time) {
	for addr, st := range p.states {
		if len(p.states) < maxTrackedAddresses {
			return
		}
		if st.conns > 0 || st.strikes > 0 {
			continue
		}
		if !st.bannedTill.IsZero() && now.Before(st.bannedTill) {
			continue
		}
		delete(p.states, addr)
	}
}

// refillAndTake adds the tokens elapsed time has earned and takes one, reporting
// whether one was available.
func refillAndTake(b *bucket, perSecond, burst float64, now time.Time) bool {
	if b.lastRefill.IsZero() {
		b.lastRefill = now
		b.tokens = burst
	}
	if elapsed := now.Sub(b.lastRefill).Seconds(); elapsed > 0 {
		b.tokens += elapsed * perSecond
		if b.tokens > burst {
			b.tokens = burst
		}
		b.lastRefill = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// Release records that a connection has ended.
func (p *Policy) Release(addr netip.Addr) {
	addr = addr.Unmap()

	p.mu.Lock()
	defer p.mu.Unlock()

	st, ok := p.states[addr]
	if !ok {
		return
	}
	if st.conns > 0 {
		st.conns--
	}
	if p.total > 0 {
		p.total--
	}
}

// Tracked reports how many addresses the policy is remembering, so a test can show
// the table does not grow without bound.
func (p *Policy) Tracked() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.states)
}
