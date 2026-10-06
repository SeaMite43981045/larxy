package access

import (
	"net/netip"
	"testing"
	"time"
)

var (
	client = netip.MustParseAddr("203.0.113.7")
	other  = netip.MustParseAddr("198.51.100.9")
	local  = netip.MustParseAddr("127.0.0.1")
)

// clock is a manual clock, so the tests describe elapsed time rather than wait for
// it.
type clock struct{ t time.Time }

func newClock() *clock { return &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }
func (c *clock) now() time.Time {
	return c.t
}
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func mustPolicy(t *testing.T, opts Options, c *clock) *Policy {
	t.Helper()
	p, err := New(opts, c.now)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p
}

func TestAllowListExemptsEverything(t *testing.T) {
	c := newClock()
	// A rate limit tight enough that the allowance has to be what lets it through.
	p := mustPolicy(t, Options{
		Allow:     []string{"127.0.0.1"},
		PerSecond: 1,
		Burst:     1,
	}, c)

	// Far more connections than the burst, with no time passing: only the exemption
	// can explain these being allowed.
	for i := 0; i < 20; i++ {
		decision := p.Allow(local)
		if !decision.Allowed {
			t.Fatalf("connection %d was refused: %s", i, decision.Reason)
		}
	}
}

func TestAllowListAdmitsOnlyWhatItNames(t *testing.T) {
	c := newClock()
	// An allow list admits what it names and refuses everything else. A list that did
	// not refuse anything outside it would be an exemption list, not an allow list —
	// and an operator locking a proxy down with one would find nothing had happened.
	p := mustPolicy(t, Options{Allow: []string{"10.0.0.0/8"}}, c)

	if d := p.Allow(netip.MustParseAddr("10.9.9.9")); !d.Allowed {
		t.Errorf("an address inside the allow range was refused: %s", d.Reason)
	}
	if d := p.Allow(netip.MustParseAddr("11.1.2.3")); d.Allowed {
		t.Error("an address outside the allow range was allowed")
	}
}

func TestAllowListWinsOverDenyList(t *testing.T) {
	c := newClock()
	// The precedence the design settled on, and it has a sharp edge worth stating:
	// an address covered by both lists is allowed, so a deny entry inside an allowed
	// range is inert.
	p := mustPolicy(t, Options{
		Allow: []string{"10.0.0.0/8"},
		Deny:  []string{"10.1.2.3"},
	}, c)

	if d := p.Allow(netip.MustParseAddr("10.1.2.3")); !d.Allowed {
		t.Errorf("an address on both lists was refused: %s", d.Reason)
	}
	if d := p.Allow(netip.MustParseAddr("10.9.9.9")); !d.Allowed {
		t.Errorf("an address inside the allow range was refused: %s", d.Reason)
	}
	// And outside it, refused — by the allow list rather than the deny list. The
	// deny entry is only reachable for addresses the allow list already admits,
	// which is why putting it inside the allowed range is a mistake.
	if d := p.Allow(netip.MustParseAddr("11.1.2.3")); d.Allowed {
		t.Error("an address outside the allow range was allowed")
	}
}

func TestDenyListRefuses(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{Deny: []string{"203.0.113.0/24"}}, c)

	if d := p.Allow(client); d.Allowed {
		t.Error("a denied address was allowed")
	}
	if d := p.Allow(other); !d.Allowed {
		t.Errorf("an unrelated address was refused: %s", d.Reason)
	}
}

func TestIPv4MappedAddressesAreUnmapped(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{Deny: []string{"203.0.113.7"}}, c)

	// The same address in its IPv4-in-IPv6 form has to hit the same rule, or the
	// deny entry is trivially bypassed.
	mapped := netip.MustParseAddr("::ffff:203.0.113.7")
	if d := p.Allow(mapped); d.Allowed {
		t.Error("the IPv4-mapped form of a denied address was allowed")
	}
}

func TestPerAddressRateLimitRefusesImmediately(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{PerSecond: 1, Burst: 3}, c)

	// The burst is available at once.
	for i := 0; i < 3; i++ {
		if d := p.Allow(client); !d.Allowed {
			t.Fatalf("connection %d of the burst was refused: %s", i+1, d.Reason)
		}
	}
	// And then the limit is a refusal, not a delay: the fourth returns at once.
	start := time.Now()
	if d := p.Allow(client); d.Allowed {
		t.Error("a connection past the burst was allowed")
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("the refusal took %v; it must not wait for a token", elapsed)
	}

	// A second later one token has been earned.
	c.advance(time.Second)
	if d := p.Allow(client); !d.Allowed {
		t.Errorf("the refilled token was not usable: %s", d.Reason)
	}
	// But not two.
	if d := p.Allow(client); d.Allowed {
		t.Error("two connections were allowed from one token")
	}
}

func TestOneAddressCannotStarveAnother(t *testing.T) {
	c := newClock()
	// This is the property the design calls out: the proxy this replaces used one
	// global bucket, so a single flooder slowed everybody down. Per-address buckets
	// keep one address's excess to itself.
	p := mustPolicy(t, Options{PerSecond: 1, Burst: 2}, c)

	for i := 0; i < 50; i++ {
		p.Allow(client)
	}
	if d := p.Allow(other); !d.Allowed {
		t.Errorf("a quiet address was refused after another address flooded: %s", d.Reason)
	}
}

func TestGlobalRateLimitIsSeparate(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{
		GlobalPerSecond: 1,
		GlobalBurst:     2,
		MaxConnections:  0,
	}, c)

	// Two allowed in total, from any addresses.
	if d := p.Allow(client); !d.Allowed {
		t.Fatalf("first refused: %s", d.Reason)
	}
	if d := p.Allow(other); !d.Allowed {
		t.Fatalf("second refused: %s", d.Reason)
	}
	if d := p.Allow(netip.MustParseAddr("192.0.2.5")); d.Allowed {
		t.Error("a third address was allowed past the global burst")
	}
}

func TestConnectionCapsCountAndRelease(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{MaxConnectionsPerIP: 2}, c)

	if d := p.Allow(client); !d.Allowed {
		t.Fatalf("first refused: %s", d.Reason)
	}
	if d := p.Allow(client); !d.Allowed {
		t.Fatalf("second refused: %s", d.Reason)
	}
	if d := p.Allow(client); d.Allowed {
		t.Error("a third concurrent connection was allowed past the per-address cap")
	}

	// Releasing frees exactly one slot.
	p.Release(client)
	if d := p.Allow(client); !d.Allowed {
		t.Errorf("a slot was not freed by Release: %s", d.Reason)
	}
	// Another address is unaffected.
	if d := p.Allow(other); !d.Allowed {
		t.Errorf("the cap leaked across addresses: %s", d.Reason)
	}
}

func TestGlobalConnectionCap(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{MaxConnections: 2}, c)

	p.Allow(client)
	p.Allow(other)
	if d := p.Allow(netip.MustParseAddr("192.0.2.5")); d.Allowed {
		t.Error("a connection was allowed past the global cap")
	}
	p.Release(other)
	if d := p.Allow(netip.MustParseAddr("192.0.2.5")); !d.Allowed {
		t.Errorf("the global cap did not free a slot: %s", d.Reason)
	}
}

func TestRepeatedRefusalsLeadToATemporaryBan(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{
		PerSecond:       1,
		Burst:           1,
		BanAfterStrikes: 3,
		BanMinutes:      10,
	}, c)

	// Spend the burst.
	if d := p.Allow(client); !d.Allowed {
		t.Fatalf("the burst was refused: %s", d.Reason)
	}
	// Three refusals trip the ban.
	for i := 0; i < 3; i++ {
		p.Allow(client)
	}

	// Even with tokens available again, the ban holds.
	c.advance(time.Minute)
	if d := p.Allow(client); d.Allowed {
		t.Error("a banned address was allowed while the ban was in force")
	}

	// And expires.
	c.advance(11 * time.Minute)
	if d := p.Allow(client); !d.Allowed {
		t.Errorf("the ban did not expire: %s", d.Reason)
	}
	// With a clean slate: it takes three fresh strikes again, not one.
	p.Allow(client) // spends the token
	p.Allow(client) // strike one
	c.advance(time.Second)
	if d := p.Allow(client); !d.Allowed {
		t.Errorf("the strike count survived the ban: %s", d.Reason)
	}
}

func TestBansDoNotAffectOtherAddresses(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{
		PerSecond:       1,
		Burst:           1,
		BanAfterStrikes: 2,
		BanMinutes:      10,
	}, c)

	p.Allow(client)
	for i := 0; i < 2; i++ {
		p.Allow(client)
	}
	if d := p.Allow(other); !d.Allowed {
		t.Errorf("another address was caught by the ban: %s", d.Reason)
	}
}

func TestStateDoesNotGrowWithoutBound(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{}, c)

	// Every address connects once and goes away. Nothing should accumulate.
	for i := 0; i < maxTrackedAddresses*2; i++ {
		addr := netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})
		if d := p.Allow(addr); !d.Allowed {
			t.Fatalf("address %d was refused: %s", i, d.Reason)
		}
		p.Release(addr)
	}

	if tracked := p.Tracked(); tracked > maxTrackedAddresses {
		t.Errorf("the table holds %d addresses, which is past its bound of %d", tracked, maxTrackedAddresses)
	}
}

func TestStateForRefusesWhenNothingCanBeEvicted(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{}, c)

	// Fill the table with addresses that all hold a connection, so none is idle
	// enough to forget.
	for i := 0; i < maxTrackedAddresses; i++ {
		addr := netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})
		if d := p.Allow(addr); !d.Allowed {
			t.Fatalf("address %d was refused while filling: %s", i, d.Reason)
		}
	}
	// The bound is a refusal rather than unbounded growth.
	extra := netip.MustParseAddr("192.0.2.200")
	if d := p.Allow(extra); d.Allowed {
		t.Error("an address was tracked past the bound with nothing evictable")
	}
	// Freeing one makes room again.
	p.Release(netip.AddrFrom4([4]byte{10, 0, 0, 0}))
	if d := p.Allow(extra); !d.Allowed {
		t.Errorf("room was not reclaimed: %s", d.Reason)
	}
}

func TestRejectsConfigurationThatCannotMeanAnything(t *testing.T) {
	c := newClock()
	cases := map[string]Options{
		"a rate with no burst":           {PerSecond: 1, Burst: 0},
		"a global rate with no burst":    {GlobalPerSecond: 1, GlobalBurst: 0},
		"a negative rate":                {PerSecond: -1},
		"a negative connection cap":      {MaxConnections: -1},
		"a ban that expires immediately": {BanAfterStrikes: 3, BanMinutes: 0},
		"an unparseable allow entry":     {Allow: []string{"not-an-address"}},
		"an unparseable deny entry":      {Deny: []string{"999.1.1.1/24"}},
	}
	for name, opts := range cases {
		if _, err := New(opts, c.now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// And the settings that do mean something.
	if _, err := New(Options{PerSecond: 1, Burst: 3}, c.now); err != nil {
		t.Errorf("a sensible rate was rejected: %v", err)
	}
	if _, err := New(Options{}, c.now); err != nil {
		t.Errorf("the zero value was rejected: %v", err)
	}
}

func TestBareAddressesAndCIDRBlocksBothWork(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{Deny: []string{"203.0.113.7", "198.51.100.0/24"}}, c)

	if d := p.Allow(client); d.Allowed {
		t.Error("a bare address in the deny list did not match")
	}
	if d := p.Allow(netip.MustParseAddr("198.51.100.200")); d.Allowed {
		t.Error("a CIDR block in the deny list did not match")
	}
	if d := p.Allow(netip.MustParseAddr("198.51.101.1")); !d.Allowed {
		t.Error("an address outside the block was refused")
	}
}
