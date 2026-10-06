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

func testTable(t *testing.T, routes []Route) *Table {
	t.Helper()
	table, err := NewTable(routes)
	if err != nil {
		t.Fatalf("NewTable: %v", err)
	}
	return table
}

func TestMatchExactIsCaseAndDotInsensitive(t *testing.T) {
	table := testTable(t, []Route{{
		Name:     "survival",
		Hosts:    []string{"Survival.Example.com"},
		Backends: []Backend{{Address: "127.0.0.1:25566"}},
	}})

	for _, host := range []string{
		"survival.example.com",
		"SURVIVAL.EXAMPLE.COM",
		"survival.example.com.",
		"survival.example.com\x00FML3\x00",
	} {
		route, ok := table.Match(host)
		if !ok {
			t.Errorf("Match(%q) found nothing", host)
			continue
		}
		if route.Name != "survival" {
			t.Errorf("Match(%q) = %q, want survival", host, route.Name)
		}
	}
}

func TestMatchWildcardPrefersLongestSuffix(t *testing.T) {
	table := testTable(t, []Route{
		{
			Name:      "broad",
			Wildcards: []string{"*.example.com"},
			Backends:  []Backend{{Address: "127.0.0.1:25566"}},
		},
		{
			Name:      "narrow",
			Wildcards: []string{"*.eu.example.com"},
			Backends:  []Backend{{Address: "127.0.0.1:25567"}},
		},
	})

	tests := []struct {
		host string
		want string
	}{
		{"a.example.com", "broad"},
		{"a.eu.example.com", "narrow"},
		{"deep.a.eu.example.com", "narrow"},
	}

	for _, tc := range tests {
		route, ok := table.Match(tc.host)
		if !ok {
			t.Errorf("Match(%q) found nothing", tc.host)
			continue
		}
		if route.Name != tc.want {
			t.Errorf("Match(%q) = %q, want %q", tc.host, route.Name, tc.want)
		}
	}
}

func TestWildcardDoesNotMatchApexOrLookalikes(t *testing.T) {
	table := testTable(t, []Route{{
		Name:      "wild",
		Wildcards: []string{"*.example.com"},
		Backends:  []Backend{{Address: "127.0.0.1:25566"}},
	}})

	// The apex is not covered by its own wildcard, and a name that merely ends
	// with the same letters must not match either.
	for _, host := range []string{"example.com", "notexample.com", "xexample.com"} {
		if route, ok := table.Match(host); ok {
			t.Errorf("Match(%q) matched route %q, want no match", host, route.Name)
		}
	}
}

func TestExactBeatsWildcard(t *testing.T) {
	table := testTable(t, []Route{
		{
			Name:      "wild",
			Wildcards: []string{"*.example.com"},
			Backends:  []Backend{{Address: "127.0.0.1:25566"}},
		},
		{
			Name:     "exact",
			Hosts:    []string{"special.example.com"},
			Backends: []Backend{{Address: "127.0.0.1:25567"}},
		},
	})

	route, ok := table.Match("special.example.com")
	if !ok {
		t.Fatal("exact host did not match")
	}
	if route.Name != "exact" {
		t.Errorf("Match returned %q, want exact", route.Name)
	}
}

func TestByName(t *testing.T) {
	table := testTable(t, []Route{{
		Name:     "lobby",
		Hosts:    []string{"lobby.example.com"},
		Backends: []Backend{{Address: "127.0.0.1:25566"}},
	}})

	if _, ok := table.ByName("lobby"); !ok {
		t.Error("ByName(lobby) found nothing")
	}
	if _, ok := table.ByName("nope"); ok {
		t.Error("ByName(nope) unexpectedly matched")
	}
}

func TestPickRotatesAcrossBackends(t *testing.T) {
	table := testTable(t, []Route{{
		Name:  "multi",
		Hosts: []string{"multi.example.com"},
		Backends: []Backend{
			{Address: "127.0.0.1:25566"},
			{Address: "127.0.0.1:25567"},
			{Address: "127.0.0.1:25568"},
		},
	}})

	route, ok := table.Match("multi.example.com")
	if !ok {
		t.Fatal("route not found")
	}

	seen := map[string]int{}
	for i := 0; i < 6; i++ {
		seen[table.Pick(route).Address]++
	}
	if len(seen) != 3 {
		t.Fatalf("selection used %d of 3 backends: %v", len(seen), seen)
	}
	for address, count := range seen {
		if count != 2 {
			t.Errorf("backend %s was chosen %d times across 6 picks, want 2", address, count)
		}
	}
}

func TestNewTableRejectsBadConfiguration(t *testing.T) {
	tests := []struct {
		name   string
		routes []Route
	}{
		{
			name:   "no name",
			routes: []Route{{Hosts: []string{"a.example.com"}, Backends: []Backend{{Address: "127.0.0.1:1"}}}},
		},
		{
			name:   "no backends",
			routes: []Route{{Name: "a", Hosts: []string{"a.example.com"}}},
		},
		{
			name:   "backend is not host:port",
			routes: []Route{{Name: "a", Hosts: []string{"a.example.com"}, Backends: []Backend{{Address: "127.0.0.1"}}}},
		},
		{
			name:   "no hostname and no wildcard",
			routes: []Route{{Name: "a", Backends: []Backend{{Address: "127.0.0.1:1"}}}},
		},
		{
			name: "duplicate route name",
			routes: []Route{
				{Name: "a", Hosts: []string{"a.example.com"}, Backends: []Backend{{Address: "127.0.0.1:1"}}},
				{Name: "a", Hosts: []string{"b.example.com"}, Backends: []Backend{{Address: "127.0.0.1:2"}}},
			},
		},
		{
			name: "same hostname claimed twice",
			routes: []Route{
				{Name: "a", Hosts: []string{"same.example.com"}, Backends: []Backend{{Address: "127.0.0.1:1"}}},
				{Name: "b", Hosts: []string{"SAME.example.com"}, Backends: []Backend{{Address: "127.0.0.1:2"}}},
			},
		},
		{
			// Host-based routing cannot work if players are handed an IP, so this
			// is a configuration error rather than something to accept silently.
			name:   "host is an IP literal",
			routes: []Route{{Name: "a", Hosts: []string{"203.0.113.9"}, Backends: []Backend{{Address: "127.0.0.1:1"}}}},
		},
		{
			name:   "wildcard without a dot",
			routes: []Route{{Name: "a", Wildcards: []string{"*example.com"}, Backends: []Backend{{Address: "127.0.0.1:1"}}}},
		},
		{
			name:   "wildcard used as an exact name",
			routes: []Route{{Name: "a", Wildcards: []string{"example.com"}, Backends: []Backend{{Address: "127.0.0.1:1"}}}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewTable(tc.routes); err == nil {
				t.Error("NewTable accepted an invalid configuration")
			}
		})
	}
}

func TestTableIsIndependentOfTheCallerSlice(t *testing.T) {
	routes := []Route{{
		Name:     "a",
		Hosts:    []string{"a.example.com"},
		Backends: []Backend{{Address: "127.0.0.1:25566"}},
	}}
	table := testTable(t, routes)

	// Mutating the input after construction must not affect the table: swapping a
	// table on reload is only safe while connections are in flight if it is truly
	// immutable.
	routes[0].Name = "changed"
	routes[0].Hosts[0] = "changed.example.com"
	routes[0].Backends[0].Address = "203.0.113.9:1"

	route, ok := table.Match("a.example.com")
	if !ok {
		t.Fatal("the table changed when the caller's slice was mutated")
	}
	if route.Name != "a" {
		t.Errorf("route name = %q, want a", route.Name)
	}
	if got := table.Pick(route).Address; got != "127.0.0.1:25566" {
		t.Errorf("backend = %q, want 127.0.0.1:25566", got)
	}
	if _, ok := table.Match("changed.example.com"); ok {
		t.Error("the table picked up a hostname added after construction")
	}
}
