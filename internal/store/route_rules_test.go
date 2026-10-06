package store

import (
	"context"
	"testing"

	"github.com/SeaMite43981045/larxy/internal/access"
)

func TestRouteRulesRoundTrip(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	if err := UpsertInstance(ctx, s.DB(), InstanceRecord{
		Name: "backend", Address: "127.0.0.1:25565", Enabled: true, Weight: 1, Forwarding: "none",
	}); err != nil {
		t.Fatalf("UpsertInstance: %v", err)
	}

	want := access.Rules{
		AllowIPs:   []string{"10.0.0.0/8", "192.168.1.5"},
		DenyIPs:    []string{"203.0.113.0/24"},
		AllowNames: []string{"Alice"},
		DenyNames:  []string{"Griefer", "Mallory"},
	}
	if err := UpsertRoute(ctx, s.DB(), RouteRecord{
		Name:      "survival",
		Hosts:     []string{"survival.example.com"},
		Instances: []string{"backend"},
		Access:    want,
	}); err != nil {
		t.Fatalf("UpsertRoute: %v", err)
	}

	_, routes, err := LoadConfig(ctx, s.DB())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(routes) != 1 {
		t.Fatalf("got %d routes, want 1", len(routes))
	}
	got := routes[0].Access

	// Order within a list is not meaningful — the panel sends what the operator
	// typed and the evaluation does not care — so compare as sets.
	assertSameSet(t, "allow_ips", got.AllowIPs, want.AllowIPs)
	assertSameSet(t, "deny_ips", got.DenyIPs, want.DenyIPs)
	assertSameSet(t, "allow_names", got.AllowNames, want.AllowNames)
	assertSameSet(t, "deny_names", got.DenyNames, want.DenyNames)
}

func TestRouteRulesAreReplacedNotMerged(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	if err := UpsertInstance(ctx, s.DB(), InstanceRecord{
		Name: "backend", Address: "127.0.0.1:25565", Enabled: true, Weight: 1, Forwarding: "none",
	}); err != nil {
		t.Fatalf("UpsertInstance: %v", err)
	}

	base := RouteRecord{Name: "survival", Hosts: []string{"a.test"}, Instances: []string{"backend"}}

	base.Access = access.Rules{DenyIPs: []string{"203.0.113.0/24"}}
	if err := UpsertRoute(ctx, s.DB(), base); err != nil {
		t.Fatalf("first UpsertRoute: %v", err)
	}

	// A removed rule has to disappear, or an operator cannot undo one.
	base.Access = access.Rules{DenyNames: []string{"Griefer"}}
	if err := UpsertRoute(ctx, s.DB(), base); err != nil {
		t.Fatalf("second UpsertRoute: %v", err)
	}

	_, routes, err := LoadConfig(ctx, s.DB())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	got := routes[0].Access
	if len(got.DenyIPs) != 0 {
		t.Errorf("the removed address rule survived: %v", got.DenyIPs)
	}
	assertSameSet(t, "deny_names", got.DenyNames, []string{"Griefer"})
}

func TestRouteRulesRejectAnUnparseableEntry(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	if err := UpsertInstance(ctx, s.DB(), InstanceRecord{
		Name: "backend", Address: "127.0.0.1:25565", Enabled: true, Weight: 1, Forwarding: "none",
	}); err != nil {
		t.Fatalf("UpsertInstance: %v", err)
	}

	// Refused where it is written, so it cannot become a configuration error that
	// stops the next reload.
	err := UpsertRoute(ctx, s.DB(), RouteRecord{
		Name:      "survival",
		Hosts:     []string{"a.test"},
		Instances: []string{"backend"},
		Access:    access.Rules{AllowIPs: []string{"not-an-address"}},
	})
	if err == nil {
		t.Fatal("an unparseable address rule was stored")
	}

	// And nothing was written, so the route does not exist half-configured.
	_, routes, err := LoadConfig(ctx, s.DB())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	for _, route := range routes {
		if route.Name == "survival" {
			t.Errorf("the route exists despite the rejected rules: %+v", route)
		}
	}
}

func TestRouteRulesDisappearWithTheirRoute(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	if err := UpsertInstance(ctx, s.DB(), InstanceRecord{
		Name: "backend", Address: "127.0.0.1:25565", Enabled: true, Weight: 1, Forwarding: "none",
	}); err != nil {
		t.Fatalf("UpsertInstance: %v", err)
	}
	if err := UpsertRoute(ctx, s.DB(), RouteRecord{
		Name:      "survival",
		Hosts:     []string{"a.test"},
		Instances: []string{"backend"},
		Access:    access.Rules{DenyNames: []string{"Griefer"}},
	}); err != nil {
		t.Fatalf("UpsertRoute: %v", err)
	}
	if err := DeleteRoute(ctx, s.DB(), "survival"); err != nil {
		t.Fatalf("DeleteRoute: %v", err)
	}

	// The foreign key cascades: a rule without its route means nothing, and leaving
	// one behind would apply it again if the name were reused.
	var count int
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM route_rules`).Scan(&count); err != nil {
		t.Fatalf("count rules: %v", err)
	}
	if count != 0 {
		t.Errorf("%d rules were left behind by the delete", count)
	}
}

func assertSameSet(t *testing.T, field string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s = %v, want %v", field, got, want)
		return
	}
	seen := map[string]int{}
	for _, value := range got {
		seen[value]++
	}
	for _, value := range want {
		seen[value]--
		if seen[value] < 0 {
			t.Errorf("%s = %v, want %v", field, got, want)
			return
		}
	}
}
