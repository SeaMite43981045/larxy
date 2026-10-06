package router

import "testing"

func TestPickHealthyWithoutAPredicateMatchesPick(t *testing.T) {
	// Two tables, because the two functions share one rotation counter: driving the
	// same table with both would advance it twice per step and compare different
	// positions rather than different functions.
	build := func() *Table {
		return mustTable(t,
			[]Instance{inst("a", "127.0.0.1:1"), inst("b", "127.0.0.1:2"), inst("c", "127.0.0.1:3")},
			[]Route{route("r", []string{"x.test"}, "a", "b", "c")},
		)
	}
	viaPick := build()
	viaHealthy := build()

	pickRoute, _ := viaPick.ByName("r")
	healthyRoute, _ := viaHealthy.ByName("r")

	// A nil predicate accepts everything, so the sequences have to be identical.
	for i := 0; i < 6; i++ {
		want, _ := viaPick.Pick(pickRoute)
		got, ok := viaHealthy.PickHealthy(healthyRoute, nil)
		if !ok {
			t.Fatal("a nil predicate accepted nothing")
		}
		if got.Name != want.Name {
			t.Fatalf("step %d: PickHealthy chose %q, Pick chose %q", i, got.Name, want.Name)
		}
	}
}

func TestPickHealthySkipsWhatThePredicateRejects(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:1"), inst("b", "127.0.0.1:2"), inst("c", "127.0.0.1:3")},
		[]Route{route("r", []string{"x.test"}, "a", "b", "c")},
	)
	r, _ := table.ByName("r")

	only := func(in *Instance) bool { return in.Name == "b" }
	for i := 0; i < 3; i++ {
		got, ok := table.PickHealthy(r, only)
		if !ok {
			t.Fatal("the single acceptable instance was not chosen")
		}
		if got.Name != "b" {
			t.Fatalf("step %d: chose %q, want b", i, got.Name)
		}
	}
}

func TestPickHealthyRotatesAmongWhatItAccepts(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:1"), inst("b", "127.0.0.1:2"), inst("c", "127.0.0.1:3")},
		[]Route{route("r", []string{"x.test"}, "a", "b", "c")},
	)
	r, _ := table.ByName("r")

	// a and c are acceptable, b is not. Selection has to spread over exactly those.
	keep := func(in *Instance) bool { return in.Name != "b" }

	seen := map[string]int{}
	for i := 0; i < 10; i++ {
		got, ok := table.PickHealthy(r, keep)
		if !ok {
			t.Fatal("nothing was chosen")
		}
		if got.Name == "b" {
			t.Fatal("an instance the predicate rejected was chosen")
		}
		seen[got.Name]++
	}
	// Both have to appear. A selection that always returned the first acceptable
	// instance would satisfy the rejection check above and fail here.
	if seen["a"] == 0 || seen["c"] == 0 {
		t.Errorf("selection did not spread: %v", seen)
	}
}

func TestPickHealthySharesTheRotationCounterWithPick(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:1"), inst("b", "127.0.0.1:2")},
		[]Route{route("r", []string{"x.test"}, "a", "b")},
	)
	r, _ := table.ByName("r")

	// One rotation, not two. A separate counter would make the sequence below repeat
	// a name instead of alternating.
	first, _ := table.Pick(r)
	second, _ := table.PickHealthy(r, nil)
	third, _ := table.Pick(r)

	if first.Name == second.Name {
		t.Errorf("Pick then PickHealthy chose %q twice", first.Name)
	}
	if second.Name == third.Name {
		t.Errorf("PickHealthy then Pick chose %q twice", second.Name)
	}
	if first.Name != third.Name {
		t.Errorf("expected the rotation to come back round to %q, got %q", first.Name, third.Name)
	}
}

func TestPickHealthyReportsNothingWhenEverythingIsRejected(t *testing.T) {
	table := mustTable(t,
		[]Instance{inst("a", "127.0.0.1:1"), inst("b", "127.0.0.1:2")},
		[]Route{route("r", []string{"x.test"}, "a", "b")},
	)
	r, _ := table.ByName("r")

	none := func(*Instance) bool { return false }
	if got, ok := table.PickHealthy(r, none); ok {
		t.Errorf("chose %q when the predicate rejected everything", got.Name)
	}

	// The fallback the data plane applies after this still works, which is the whole
	// reason the failure is reported rather than papered over here.
	if _, ok := table.Pick(r); !ok {
		t.Error("Pick found nothing after PickHealthy rejected everything")
	}
}

func TestPickHealthyIgnoresDisabledInstancesFirst(t *testing.T) {
	a := inst("a", "127.0.0.1:1")
	a.Enabled = disabled()
	table := mustTable(t,
		[]Instance{a, inst("b", "127.0.0.1:2")},
		[]Route{route("r", []string{"x.test"}, "a", "b")},
	)
	r, _ := table.ByName("r")

	// Disabled is a stronger statement than unreachable: a paused backend must not be
	// chosen even by a predicate that would accept it.
	acceptAll := func(*Instance) bool { return true }
	got, ok := table.PickHealthy(r, acceptAll)
	if !ok {
		t.Fatal("nothing was chosen")
	}
	if got.Name != "b" {
		t.Errorf("chose %q, want the enabled instance", got.Name)
	}
}
