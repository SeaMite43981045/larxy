package diag

import (
	"strings"
	"testing"
	"time"

	"github.com/SeaMite43981045/larxy/internal/health"
	"github.com/SeaMite43981045/larxy/internal/router"
)

func enabled(v bool) *bool { return &v }

// state builds a State whose RouteInstances behaves like the real table's, so a
// check cannot pass here while disagreeing with routing.
func state(instances []*router.Instance, routes []*router.Route, probes map[string]health.Result, listeners []string) State {
	return State{
		Instances: instances,
		Routes:    routes,
		RouteInstances: func(r *router.Route) []*router.Instance {
			var out []*router.Instance
			for _, name := range r.Instances {
				for _, in := range instances {
					if in.Name == name && in.IsEnabled() {
						out = append(out, in)
					}
				}
			}
			return out
		},
		Health:    probes,
		Listeners: listeners,
	}
}

func healthy() health.Result {
	return health.Result{CheckedAt: time.Now(), Healthy: true, Version: "Paper"}
}

func down(reason string) health.Result {
	return health.Result{CheckedAt: time.Now(), Healthy: false, Error: reason}
}

func codes(findings []Finding) []string {
	out := make([]string, 0, len(findings))
	for _, f := range findings {
		out = append(out, f.Code)
	}
	return out
}

func has(findings []Finding, code string) *Finding {
	for i := range findings {
		if findings[i].Code == code {
			return &findings[i]
		}
	}
	return nil
}

func TestARouteWithEveryInstanceDisabledIsAnError(t *testing.T) {
	// The finding this package was written for: routing skips a disabled instance,
	// so the route cannot serve anybody while the instance page may still show it as
	// healthy.
	instances := []*router.Instance{
		{Name: "paused", Address: "127.0.0.1:25566", Enabled: enabled(false)},
	}
	routes := []*router.Route{{Name: "survival", Hosts: []string{"a.test"}, Instances: []string{"paused"}}}

	// Healthy on purpose: the point is that health must not mask this.
	findings := Check(state(instances, routes, map[string]health.Result{"paused": healthy()}, []string{"0.0.0.0:25565"}))

	finding := has(findings, "route_no_capacity")
	if finding == nil {
		t.Fatalf("no capacity finding was produced: %v", codes(findings))
	}
	if finding.Severity != SeverityError {
		t.Errorf("severity = %q, want error", finding.Severity)
	}
	if finding.Route != "survival" {
		t.Errorf("route = %q", finding.Route)
	}
	if finding.Advice == "" {
		t.Error("the finding says what is wrong but not what to do")
	}
}

func TestARouteWithAnEnabledInstanceIsFine(t *testing.T) {
	instances := []*router.Instance{{Name: "live", Address: "127.0.0.1:25566"}}
	routes := []*router.Route{{Name: "survival", Hosts: []string{"a.test"}, Instances: []string{"live"}}}

	findings := Check(state(instances, routes,
		map[string]health.Result{"live": healthy()}, []string{"0.0.0.0:25565"}))

	if len(findings) != 0 {
		t.Errorf("a working configuration produced findings: %v", codes(findings))
	}
}

func TestAnUnreachableInstanceIsAWarning(t *testing.T) {
	instances := []*router.Instance{{Name: "live", Address: "127.0.0.1:25566"}}
	routes := []*router.Route{{Name: "survival", Hosts: []string{"a.test"}, Instances: []string{"live"}}}

	findings := Check(state(instances, routes,
		map[string]health.Result{"live": down("dial tcp: connection refused")}, []string{"0.0.0.0:25565"}))

	finding := has(findings, "instance_unreachable")
	if finding == nil {
		t.Fatalf("no unreachable finding: %v", codes(findings))
	}
	if finding.Severity != SeverityWarning {
		t.Errorf("severity = %q, want warning", finding.Severity)
	}
	if !strings.Contains(finding.Message, "connection refused") {
		t.Errorf("the message does not carry the reason: %q", finding.Message)
	}
}

func TestADisabledInstanceIsNotReportedAsUnreachable(t *testing.T) {
	// It is not in rotation, so "unreachable" would be noise about a backend nobody
	// is being sent to.
	instances := []*router.Instance{
		{Name: "paused", Address: "127.0.0.1:25566", Enabled: enabled(false)},
		{Name: "live", Address: "127.0.0.1:25567"},
	}
	routes := []*router.Route{{Name: "survival", Hosts: []string{"a.test"}, Instances: []string{"live"}}}

	findings := Check(state(instances, routes, map[string]health.Result{
		"paused": down("dial tcp: connection refused"),
		"live":   healthy(),
	}, []string{"0.0.0.0:25565"}))

	if finding := has(findings, "instance_unreachable"); finding != nil {
		t.Errorf("a disabled instance was reported as unreachable: %+v", finding)
	}
}

func TestForwardingMismatchNamesTheSettingToChange(t *testing.T) {
	cases := map[string]struct {
		mode   router.ForwardingMode
		expect string
	}{
		"proxy v2":     {router.ForwardProxyV2, "proxies.proxy-protocol"},
		"bungee":       {router.ForwardBungeeLegacy, "settings.bungeecord"},
		"none is fine": {router.ForwardNone, ""},
	}

	for name, tc := range cases {
		instances := []*router.Instance{{Name: "live", Address: "127.0.0.1:25566", Forwarding: tc.mode}}
		routes := []*router.Route{{Name: "survival", Hosts: []string{"a.test"}, Instances: []string{"live"}}}
		findings := Check(state(instances, routes,
			map[string]health.Result{"live": down("connection reset by peer")}, []string{"0.0.0.0:25565"}))

		finding := has(findings, "forwarding_mismatch")
		if tc.expect == "" {
			if finding != nil {
				t.Errorf("%s: a mismatch was reported for a mode that needs no backend config: %+v", name, finding)
			}
			continue
		}
		if finding == nil {
			t.Errorf("%s: no mismatch finding: %v", name, codes(findings))
			continue
		}
		// The advice has to name the actual setting: "check your backend config" is
		// what the operator already knows.
		if !strings.Contains(finding.Advice, tc.expect) {
			t.Errorf("%s: the advice does not mention %q: %s", name, tc.expect, finding.Advice)
		}
	}
}

func TestTheProxyV2FirewallRequirementIsAlwaysStated(t *testing.T) {
	// larxy cannot see the backend's firewall, so this is advice rather than a
	// verdict — but it must appear even when everything is healthy, because the
	// failure it prevents is silent and severe.
	instances := []*router.Instance{{
		Name: "live", Address: "127.0.0.1:25566", Forwarding: router.ForwardProxyV2,
	}}
	routes := []*router.Route{{Name: "survival", Hosts: []string{"a.test"}, Instances: []string{"live"}}}

	findings := Check(state(instances, routes,
		map[string]health.Result{"live": healthy()}, []string{"0.0.0.0:25565"}))

	finding := has(findings, "proxy_v2_firewall")
	if finding == nil {
		t.Fatalf("the firewall requirement was not stated: %v", codes(findings))
	}
	if finding.Severity != SeverityInfo {
		t.Errorf("severity = %q, want info: it states a requirement, not a detected fault", finding.Severity)
	}
	if !strings.Contains(finding.Message, "live") {
		t.Errorf("the message does not name the instance: %q", finding.Message)
	}
}

func TestALoopbackListenerIsReported(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:25565": true,
		"[::1]:25565":     true,
		"localhost:25565": true,
		"0.0.0.0:25565":   false,
		"[::]:25565":      false,
		":25565":          false,
	}

	for bind, wantLoopback := range cases {
		findings := Check(State{Listeners: []string{bind}})
		finding := has(findings, "listener_loopback")
		if wantLoopback && finding == nil {
			t.Errorf("%s: no loopback finding", bind)
		}
		if !wantLoopback && finding != nil {
			t.Errorf("%s: reported as loopback, which it is not", bind)
		}
	}
}

func TestAnEmptyConfigurationSaysSo(t *testing.T) {
	findings := Check(State{Listeners: []string{"0.0.0.0:25565"}})
	finding := has(findings, "nothing_configured")
	if finding == nil {
		t.Fatalf("an empty configuration produced no finding: %v", codes(findings))
	}
	if finding.Severity != SeverityInfo {
		t.Errorf("severity = %q, want info", finding.Severity)
	}

	// Instances but no routes is a different situation and gets its own finding.
	instances := []*router.Instance{{Name: "live", Address: "127.0.0.1:25566"}}
	findings = Check(State{Instances: instances, Listeners: []string{"0.0.0.0:25565"}})
	if has(findings, "no_routes") == nil {
		t.Errorf("instances without routes produced no finding: %v", codes(findings))
	}
}

func TestFindingsComeBackMostSevereFirst(t *testing.T) {
	instances := []*router.Instance{
		{Name: "paused", Address: "127.0.0.1:25566", Enabled: enabled(false)},
		{Name: "down", Address: "127.0.0.1:25567", Forwarding: router.ForwardProxyV2},
	}
	routes := []*router.Route{
		{Name: "broken", Hosts: []string{"a.test"}, Instances: []string{"paused"}},
		{Name: "flaky", Hosts: []string{"b.test"}, Instances: []string{"down"}},
	}

	findings := Check(state(instances, routes,
		map[string]health.Result{"down": down("refused")}, []string{"127.0.0.1:25565"}))

	last := -1
	for _, f := range findings {
		if rank := f.Severity.rank(); rank < last {
			t.Fatalf("findings are out of order: %v", codes(findings))
		} else {
			last = rank
		}
	}
	if len(findings) < 3 {
		t.Errorf("expected at least three findings, got %v", codes(findings))
	}
}

func TestAnUnparsableListenerIsNotCalledLoopback(t *testing.T) {
	// A binding larxy would reject at startup must not be reported as a loopback bind
	// by accident, or the advice would be about the wrong problem.
	if finding := has(Check(State{Listeners: []string{"not-an-address"}}), "listener_loopback"); finding != nil {
		t.Errorf("an unparsable bind was reported as loopback: %+v", finding)
	}
}
