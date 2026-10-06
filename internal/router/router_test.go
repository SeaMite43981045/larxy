package router

import "testing"

func TestNormaliseHost(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"plain name", "survival.example.com", "survival.example.com"},
		{"upper case is folded", "Survival.Example.COM", "survival.example.com"},
		{"root zone dot is dropped", "survival.example.com.", "survival.example.com"},
		{
			// Forge appends its own token after a null byte.
			name: "forge token is cut",
			raw:  "survival.example.com\x00FML3\x00",
			want: "survival.example.com",
		},
		{
			// infinity-filter appends \GUID\IP.
			name: "infinity filter suffix is cut",
			raw:  `survival.example.com\2f8a1c0e\203.0.113.7`,
			want: "survival.example.com",
		},
		{"surrounding space is trimmed", "  survival.example.com  ", "survival.example.com"},
		{"combination", " Survival.Example.com.\x00FML\x00 ", "survival.example.com"},
		{"empty stays empty", "", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormaliseHost(tc.raw); got != tc.want {
				t.Errorf("NormaliseHost(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestIsIPLiteral(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "203.0.113.9", "::1", "[::1]"} {
		if !IsIPLiteral(ip) {
			t.Errorf("%q should be recognised as an IP literal", ip)
		}
	}
	for _, host := range []string{"example.com", "mc.example.com", ""} {
		if IsIPLiteral(host) {
			t.Errorf("%q should not be recognised as an IP literal", host)
		}
	}
}

// disabled returns a pointer suitable for Instance.Enabled.
func disabled() *bool { v := false; return &v }

func inst(name, address string) Instance {
	return Instance{Name: name, Address: address}
}

func route(name string, hosts []string, instances ...string) Route {
	return Route{Name: name, Hosts: hosts, Instances: instances}
}

func mustTable(t *testing.T, instances []Instance, routes []Route) *Table {
	t.Helper()
	table, err := NewTable(instances, routes)
	if err != nil {
		t.Fatalf("NewTable: %v", err)
	}
	return table
}

func TestMatchExactIsCaseAndDotInsensitive(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("survival", "127.0.0.1:25566")},
		[]Route{route("survival", []string{"Survival.Example.com"}, "survival")},
	)

	for _, host := range []string{
		"survival.example.com",
		"SURVIVAL.EXAMPLE.COM",
		"survival.example.com.",
		"survival.example.com\x00FML3\x00",
	} {
		r, ok := table.Match(host)
		if !ok {
			t.Errorf("Match(%q) found nothing", host)
			continue
		}
		if r.Name != "survival" {
			t.Errorf("Match(%q) = %q, want survival", host, r.Name)
		}
	}
}

func TestMatchWildcardPrefersLongestSuffix(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:25566"), inst("b", "127.0.0.1:25567")},
		[]Route{
			{Name: "broad", Wildcards: []string{"*.example.com"}, Instances: []string{"a"}},
			{Name: "narrow", Wildcards: []string{"*.eu.example.com"}, Instances: []string{"b"}},
		},
	)

	tests := []struct {
		host string
		want string
	}{
		{"a.example.com", "broad"},
		{"a.eu.example.com", "narrow"},
		{"deep.a.eu.example.com", "narrow"},
	}

	for _, tc := range tests {
		r, ok := table.Match(tc.host)
		if !ok {
			t.Errorf("Match(%q) found nothing", tc.host)
			continue
		}
		if r.Name != tc.want {
			t.Errorf("Match(%q) = %q, want %q", tc.host, r.Name, tc.want)
		}
	}
}

func TestWildcardDoesNotMatchApexOrLookalikes(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:25566")},
		[]Route{{Name: "wild", Wildcards: []string{"*.example.com"}, Instances: []string{"a"}}},
	)

	for _, host := range []string{"example.com", "notexample.com", "xexample.com"} {
		if r, ok := table.Match(host); ok {
			t.Errorf("Match(%q) matched route %q, want no match", host, r.Name)
		}
	}
}

func TestExactBeatsWildcard(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:25566"), inst("b", "127.0.0.1:25567")},
		[]Route{
			{Name: "wild", Wildcards: []string{"*.example.com"}, Instances: []string{"a"}},
			route("exact", []string{"special.example.com"}, "b"),
		},
	)

	r, ok := table.Match("special.example.com")
	if !ok {
		t.Fatal("exact host did not match")
	}
	if r.Name != "exact" {
		t.Errorf("Match returned %q, want exact", r.Name)
	}
}

func TestByNameAndInstanceLookup(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("lobby", "127.0.0.1:25566")},
		[]Route{route("lobby", []string{"lobby.example.com"}, "lobby")},
	)

	if _, ok := table.ByName("lobby"); !ok {
		t.Error("ByName(lobby) found nothing")
	}
	if _, ok := table.ByName("nope"); ok {
		t.Error("ByName(nope) unexpectedly matched")
	}
	if in, ok := table.Instance("lobby"); !ok || in.Address != "127.0.0.1:25566" {
		t.Errorf("Instance(lobby) = %+v, %v", in, ok)
	}
}

func TestPickRotatesAcrossInstances(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "10.0.0.1:1"), inst("b", "10.0.0.2:2"), inst("c", "10.0.0.3:3")},
		[]Route{route("multi", []string{"multi.example.com"}, "a", "b", "c")},
	)

	r, ok := table.Match("multi.example.com")
	if !ok {
		t.Fatal("route not found")
	}

	seen := map[string]int{}
	for i := 0; i < 6; i++ {
		in, ok := table.Pick(r)
		if !ok {
			t.Fatal("Pick found no instance")
		}
		seen[in.Name]++
	}
	if len(seen) != 3 {
		t.Fatalf("selection used %d of 3 instances: %v", len(seen), seen)
	}
	for name, count := range seen {
		if count != 2 {
			t.Errorf("instance %s was chosen %d times across 6 picks, want 2", name, count)
		}
	}
}

func TestPickSkipsDisabledInstances(t *testing.T) {
	table := mustTable(t,
		[]Instance{
			{Name: "a", Address: "10.0.0.1:1"},
			{Name: "b", Address: "10.0.0.2:2", Enabled: disabled()},
		},
		[]Route{route("r", []string{"r.example.com"}, "a", "b")},
	)

	r, _ := table.Match("r.example.com")
	for i := 0; i < 5; i++ {
		in, ok := table.Pick(r)
		if !ok {
			t.Fatal("Pick found no instance")
		}
		if in.Name != "a" {
			t.Fatalf("Pick chose the disabled instance %q", in.Name)
		}
	}
}

func TestPickReportsWhenEverythingIsDisabled(t *testing.T) {
	table := mustTable(t,
		[]Instance{{Name: "a", Address: "10.0.0.1:1", Enabled: disabled()}},
		[]Route{route("r", []string{"r.example.com"}, "a")},
	)

	r, _ := table.Match("r.example.com")
	if in, ok := table.Pick(r); ok {
		t.Fatalf("Pick returned %q for an all-disabled route", in.Name)
	}
}

func TestOmittedEnabledMeansEnabled(t *testing.T) {
	// The pointer exists precisely so that a config file which omits the field
	// does not silently disable the instance.
	var zero Instance
	if !zero.IsEnabled() {
		t.Error("Instance{} should be enabled")
	}
	var in Instance
	if !in.IsEnabled() {
		t.Error("a zero-valued Instance should be enabled")
	}
	in.Enabled = disabled()
	if in.IsEnabled() {
		t.Error("an explicitly disabled instance should not be enabled")
	}
}

func TestNewTableRejectsBadConfiguration(t *testing.T) {
	okInst := inst("a", "127.0.0.1:25566")

	tests := []struct {
		name      string
		instances []Instance
		routes    []Route
	}{
		{
			name:      "instance without a name",
			instances: []Instance{{Address: "127.0.0.1:1"}},
		},
		{
			name:      "instance address is not host:port",
			instances: []Instance{{Name: "a", Address: "127.0.0.1"}},
		},
		{
			name:      "duplicate instance name",
			instances: []Instance{inst("a", "127.0.0.1:1"), inst("a", "127.0.0.1:2")},
		},
		{
			name:      "negative weight",
			instances: []Instance{{Name: "a", Address: "127.0.0.1:1", Weight: -1}},
		},
		{
			name:      "unknown forwarding mode",
			instances: []Instance{{Name: "a", Address: "127.0.0.1:1", Forwarding: "carrier_pigeon"}},
		},
		{
			name:      "route without a name",
			instances: []Instance{okInst},
			routes:    []Route{{Hosts: []string{"a.example.com"}, Instances: []string{"a"}}},
		},
		{
			name:      "route with no instances",
			instances: []Instance{okInst},
			routes:    []Route{{Name: "r", Hosts: []string{"a.example.com"}}},
		},
		{
			name:      "route referencing an unknown instance",
			instances: []Instance{okInst},
			routes:    []Route{route("r", []string{"a.example.com"}, "ghost")},
		},
		{
			name:      "route matching no hostname",
			instances: []Instance{okInst},
			routes:    []Route{{Name: "r", Instances: []string{"a"}}},
		},
		{
			name:      "duplicate route name",
			instances: []Instance{okInst},
			routes:    []Route{route("r", []string{"a.example.com"}, "a"), route("r", []string{"b.example.com"}, "a")},
		},
		{
			name:      "same hostname claimed twice",
			instances: []Instance{okInst},
			routes:    []Route{route("r1", []string{"same.example.com"}, "a"), route("r2", []string{"SAME.example.com"}, "a")},
		},
		{
			name:      "host is an IP literal",
			instances: []Instance{okInst},
			routes:    []Route{route("r", []string{"203.0.113.9"}, "a")},
		},
		{
			name:      "wildcard without a dot",
			instances: []Instance{okInst},
			routes:    []Route{{Name: "r", Wildcards: []string{"*example.com"}, Instances: []string{"a"}}},
		},
		{
			name:      "wildcard used as an exact name",
			instances: []Instance{okInst},
			routes:    []Route{{Name: "r", Wildcards: []string{"example.com"}, Instances: []string{"a"}}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewTable(tc.instances, tc.routes); err == nil {
				t.Error("NewTable accepted an invalid configuration")
			}
		})
	}
}

func TestTableIsIndependentOfTheCallerSlices(t *testing.T) {
	instances := []Instance{inst("a", "127.0.0.1:25566")}
	routes := []Route{route("a", []string{"a.example.com"}, "a")}
	table := mustTable(t, instances, routes)

	// Mutating the inputs after construction must not affect the table: swapping
	// a table on reload is only safe while connections are in flight if it is
	// truly immutable.
	instances[0].Address = "203.0.113.9:1"
	instances[0].Name = "renamed"
	routes[0].Name = "changed"
	routes[0].Hosts[0] = "changed.example.com"
	routes[0].Instances[0] = "ghost"

	r, ok := table.Match("a.example.com")
	if !ok {
		t.Fatal("the table changed when the caller's slices were mutated")
	}
	in, ok := table.Pick(r)
	if !ok {
		t.Fatal("Pick failed after the caller's slices were mutated")
	}
	if in.Address != "127.0.0.1:25566" {
		t.Errorf("instance address = %q, want 127.0.0.1:25566", in.Address)
	}
	if _, ok := table.Instance("renamed"); ok {
		t.Error("the table picked up an instance renamed after construction")
	}
	if _, ok := table.Match("changed.example.com"); ok {
		t.Error("the table picked up a hostname added after construction")
	}
}
