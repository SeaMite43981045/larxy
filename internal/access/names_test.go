package access

import "testing"

func TestNameDenyListRefuses(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{DenyNames: []string{"Griefer"}}, c)

	if d := p.AllowName("Griefer"); d.Allowed {
		t.Error("a denied name was allowed")
	}
	if d := p.AllowName("Friend"); !d.Allowed {
		t.Errorf("an unrelated name was refused: %s", d.Reason)
	}
}

func TestNameMatchingIsCaseInsensitive(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{DenyNames: []string{"Griefer"}}, c)

	// Minecraft treats names as case-insensitive for uniqueness, so a rule that
	// only matched the stored spelling would be trivially bypassed by changing case.
	for _, spelling := range []string{"griefer", "GRIEFER", "gRiEfEr"} {
		if d := p.AllowName(spelling); d.Allowed {
			t.Errorf("%q was allowed past a rule for Griefer", spelling)
		}
	}
}

func TestNameAllowListRefusesEverythingElse(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{AllowNames: []string{"Alice", "Bob"}}, c)

	if d := p.AllowName("alice"); !d.Allowed {
		t.Errorf("an allowed name was refused: %s", d.Reason)
	}
	// An allow list that did not refuse everything else would mean nothing.
	if d := p.AllowName("Mallory"); d.Allowed {
		t.Error("a name outside the allow list was allowed")
	}
}

func TestNameAllowListWinsOverDenyList(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{
		AllowNames: []string{"Alice"},
		DenyNames:  []string{"Alice"},
	}, c)

	// The same precedence as for addresses, stated once here so the two cannot
	// drift apart.
	if d := p.AllowName("Alice"); !d.Allowed {
		t.Errorf("an allow-listed name was refused by the deny list: %s", d.Reason)
	}
}

func TestNoNameRulesAllowsEveryone(t *testing.T) {
	c := newClock()
	p := mustPolicy(t, Options{}, c)

	if p.HasNameRules() {
		t.Error("a policy with no name rules reports that it has some")
	}
	if d := p.AllowName("Anyone"); !d.Allowed {
		t.Errorf("a name was refused with no rules configured: %s", d.Reason)
	}
}

func TestHasNameRulesDetectsEitherList(t *testing.T) {
	c := newClock()

	none := mustPolicy(t, Options{}, c)
	if none.HasNameRules() {
		t.Error("neither list configured, but rules are reported")
	}

	allowOnly := mustPolicy(t, Options{AllowNames: []string{"Alice"}}, c)
	if !allowOnly.HasNameRules() {
		t.Error("an allow list was not reported as a rule")
	}

	denyOnly := mustPolicy(t, Options{DenyNames: []string{"Mallory"}}, c)
	if !denyOnly.HasNameRules() {
		t.Error("a deny list was not reported as a rule")
	}

	// Blank entries are not rules: the data plane should not start reading login
	// starts for an empty string in a list.
	blank := mustPolicy(t, Options{DenyNames: []string{"", "   "}}, c)
	if blank.HasNameRules() {
		t.Error("blank entries were treated as rules")
	}
}

func TestNilPolicyAllowsEverything(t *testing.T) {
	// The data plane holds a possibly-nil policy, and asking a nil one must not
	// panic on the path every login takes.
	var p *Policy
	if d := p.AllowName("Anyone"); !d.Allowed {
		t.Error("a nil policy refused a name")
	}
	if got := p.DenyMessage(); got == "" {
		t.Error("a nil policy has no default message")
	}
}

func TestDenyMessageHasADefault(t *testing.T) {
	c := newClock()

	bare := mustPolicy(t, Options{DenyNames: []string{"Mallory"}}, c)
	if bare.DenyMessage() == "" {
		t.Error("no default message")
	}

	// A configured message is used as it is, with surrounding space trimmed.
	custom := mustPolicy(t, Options{
		DenyNames:   []string{"Mallory"},
		DenyMessage: "  Come back later.  ",
	}, c)
	if got := custom.DenyMessage(); got != "Come back later." {
		t.Errorf("DenyMessage = %q", got)
	}
}
