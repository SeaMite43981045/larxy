package router

import (
	"net/netip"
	"testing"

	"github.com/SeaMite43981045/larxy/internal/access"
)

var (
	inside  = netip.MustParseAddr("10.1.2.3")
	outside = netip.MustParseAddr("203.0.113.9")
)

func rulesWithDenyIP(values ...string) access.Rules {
	return access.Rules{DenyIPs: values}
}

func rulesWithAllowIP(values ...string) access.Rules {
	return access.Rules{AllowIPs: values}
}

func rulesWithDenyName(values ...string) access.Rules {
	return access.Rules{DenyNames: values}
}

func TestRouteWithoutRulesAdmitsEveryone(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:1")},
		[]Route{route("r", []string{"x.test"}, "a")},
	)
	r, _ := table.ByName("r")

	if !r.AllowsAddress(outside).Allowed {
		t.Error("a route with no rules refused an address")
	}
	if !r.AllowsName("Anyone").Allowed {
		t.Error("a route with no rules refused a name")
	}
	if r.HasNameRules() {
		t.Error("a route with no rules claims to have name rules")
	}
}

func TestRouteDenyListIsScopedToTheRoute(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:1")},
		[]Route{
			{Name: "restricted", Hosts: []string{"a.test"}, Instances: []string{"a"},
				Access: rulesWithDenyIP("127.0.0.1")},
			route("open", []string{"b.test"}, "a"),
		},
	)

	restricted, _ := table.ByName("restricted")
	open, _ := table.ByName("open")

	// The whole point: the same client is refused by one route and admitted by
	// another. A rule that leaked across routes would be worse than none, because it
	// would be invisible from the route that appeared to be open.
	if restricted.AllowsAddress(netip.MustParseAddr("127.0.0.1")).Allowed {
		t.Error("the restricted route admitted a denied address")
	}
	if !open.AllowsAddress(netip.MustParseAddr("127.0.0.1")).Allowed {
		t.Error("the open route was affected by another route's rules")
	}
}

func TestRouteAllowListAdmitsOnlyWhatItNames(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:1")},
		[]Route{{Name: "r", Hosts: []string{"x.test"}, Instances: []string{"a"},
			Access: rulesWithAllowIP("10.0.0.0/8")}},
	)
	r, _ := table.ByName("r")

	if !r.AllowsAddress(inside).Allowed {
		t.Error("an address inside the allow range was refused")
	}
	if r.AllowsAddress(outside).Allowed {
		t.Error("an address outside the allow range was admitted")
	}
}

func TestRouteNameRulesNeedTheLoginStart(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:1")},
		[]Route{{Name: "r", Hosts: []string{"x.test"}, Instances: []string{"a"},
			Access: rulesWithDenyName("Griefer")}},
	)
	r, _ := table.ByName("r")

	// HasNameRules is what tells the data plane to read a login start before dialling.
	// A route that refused by name without it would decide too late to matter.
	if !r.HasNameRules() {
		t.Error("a route with a name rule does not report needing the login start")
	}
	if r.AllowsName("griefer").Allowed {
		t.Error("a denied name was admitted, case-insensitively")
	}
	if !r.AllowsName("Friend").Allowed {
		t.Error("an unrelated name was refused")
	}
}

func TestABadRouteRuleStopsTheTableBeingBuilt(t *testing.T) {
	// Refused when the table is built rather than on the connection it would have
	// decided: a rule that cannot be parsed cannot be enforced, and silently ignoring
	// it would leave a route that looks protected and is not.
	_, err := NewTable(
		[]Instance{inst("a", "127.0.0.1:1")},
		[]Route{{Name: "r", Hosts: []string{"x.test"}, Instances: []string{"a"},
			Access: rulesWithAllowIP("definitely-not-an-address")}},
	)
	if err == nil {
		t.Fatal("a table was built with an unparseable route rule")
	}
}

func TestRouteAccessIsCopiedNotShared(t *testing.T) {
	src := Route{Name: "r", Hosts: []string{"x.test"}, Instances: []string{"a"},
		Access: rulesWithDenyIP("203.0.113.0/24")}
	table := mustTable(t, []Instance{inst("a", "127.0.0.1:1")}, []Route{src})

	// The table is meant to be immutable, so a caller mutating the slice it passed in
	// must not change a live route.
	src.Access.DenyIPs[0] = "1.2.3.4"

	got, _ := table.ByName("r")
	if got.AllowsAddress(outside).Allowed {
		t.Error("the route's rule changed when the caller's slice was mutated")
	}
}
