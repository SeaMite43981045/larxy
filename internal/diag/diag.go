// Package diag checks a running configuration for the mistakes that stay invisible
// until a player complains.
//
// It exists because several of the ways this proxy can be wrong produce a working
// panel and a broken server list. A route whose every instance is disabled, a
// backend that cannot speak the forwarding mode it is configured for, a listener
// bound to loopback: all of them look fine from the dashboard unless something
// says otherwise.
//
// Checks are deliberately about state larxy can see. The one it cannot see — whether
// the backend's port is firewalled to the proxy alone — is reported as advice rather
// than as a verdict, because a check that guesses is worse than no check.
package diag

import (
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/SeaMite43981045/larxy/internal/health"
	"github.com/SeaMite43981045/larxy/internal/router"
)

// Severity ranks a finding.
type Severity string

const (
	// SeverityError is a configuration that cannot work.
	SeverityError Severity = "error"
	// SeverityWarning is a configuration that works but will not do what the
	// operator expects, or that is failing right now.
	SeverityWarning Severity = "warning"
	// SeverityInfo states a requirement larxy cannot verify.
	SeverityInfo Severity = "info"
)

func (s Severity) rank() int {
	switch s {
	case SeverityError:
		return 0
	case SeverityWarning:
		return 1
	default:
		return 2
	}
}

// Finding is one thing worth telling the operator about.
type Finding struct {
	Severity Severity `json:"severity"`
	// Code is a stable identifier, so the panel can key on it and tests can assert
	// on it without matching prose that will be reworded.
	Code string `json:"code"`
	// Message is what is wrong, in one sentence.
	Message string `json:"message"`
	// Advice is what to do about it, when there is something specific to do.
	Advice string `json:"advice,omitempty"`
	// Route and Instance name what the finding is about, so the panel can link to it.
	Route    string `json:"route,omitempty"`
	Instance string `json:"instance,omitempty"`
}

// State is what the checks look at. Everything is passed in rather than fetched, so
// the checks are pure and testable without a server.
type State struct {
	// Instances and Routes are the running configuration.
	Instances []*router.Instance
	Routes    []*router.Route
	// RouteInstances resolves a route's usable instances. It is the same function the
	// data plane uses, so a check cannot disagree with routing about who is in
	// rotation.
	RouteInstances func(*router.Route) []*router.Instance
	// Health is the last probe per instance name. Absent means never probed.
	Health map[string]health.Result
	// Listeners are the configured listener binds.
	Listeners []string
}

// Check runs every check and returns the findings, most severe first.
func Check(state State) []Finding {
	var findings []Finding
	findings = append(findings, checkRouteCapacity(state)...)
	findings = append(findings, checkInstances(state)...)
	findings = append(findings, checkForwarding(state)...)
	findings = append(findings, checkListeners(state)...)
	findings = append(findings, checkEmpty(state)...)

	sort.SliceStable(findings, func(i, j int) bool {
		if a, b := findings[i].Severity.rank(), findings[j].Severity.rank(); a != b {
			return a < b
		}
		if findings[i].Code != findings[j].Code {
			return findings[i].Code < findings[j].Code
		}
		// Named entities sort by name so the list does not reshuffle between loads.
		if findings[i].Route != findings[j].Route {
			return findings[i].Route < findings[j].Route
		}
		return findings[i].Instance < findings[j].Instance
	})
	return findings
}

// checkRouteCapacity reports routes that cannot serve anybody.
//
// This is the finding that prompted the package: an instance that is disabled is
// skipped by routing but was still being probed and shown as healthy, so the panel
// said the backend was fine while every player was told there was none.
func checkRouteCapacity(state State) []Finding {
	if state.RouteInstances == nil {
		return nil
	}
	var out []Finding
	for _, route := range state.Routes {
		usable := state.RouteInstances(route)
		if len(usable) > 0 {
			continue
		}
		out = append(out, Finding{
			Severity: SeverityError,
			Code:     "route_no_capacity",
			Route:    route.Name,
			Message: fmt.Sprintf(
				"route %q names %d instance(s) and none of them is enabled, so every player sees \"backend unavailable\"",
				route.Name, len(route.Instances)),
			Advice: "Enable one of the instances on the instances page, or point this route at an instance that is enabled.",
		})
	}
	return out
}

// checkInstances reports enabled instances that are not answering.
func checkInstances(state State) []Finding {
	var out []Finding
	for _, in := range state.Instances {
		if !in.IsEnabled() {
			// Not in rotation, so there is nothing to report: the probe does not even
			// touch it.
			continue
		}
		res, probed := state.Health[in.Name]
		if !probed || !res.Known() || res.Healthy {
			continue
		}
		finding := Finding{
			Severity: SeverityWarning,
			Code:     "instance_unreachable",
			Instance: in.Name,
			Message: fmt.Sprintf("instance %q at %s is not answering (%s)",
				in.Name, in.Address, firstLine(res.Error)),
			Advice: "Check that the backend is running and that the address and port are right.",
		}
		out = append(out, finding)
	}
	return out
}

// checkForwarding pairs an unreachable backend with the forwarding mode that is the
// most likely reason, and states the firewall requirement that goes with it.
func checkForwarding(state State) []Finding {
	var out []Finding

	// The advisory is emitted whenever PROXY protocol is in use, healthy or not.
	//
	// It has to be advice: larxy sends the header and cannot see whether the backend's
	// port is reachable from anywhere else. The design calls this a mandatory
	// operator action, because a backend that accepts PROXY headers from anyone lets
	// any client forge its own source address, and the failure is silent.
	var proxyV2 []string
	for _, in := range state.Instances {
		if in.IsEnabled() && in.Forwarding == router.ForwardProxyV2 {
			proxyV2 = append(proxyV2, in.Name)
		}
	}
	if len(proxyV2) > 0 {
		out = append(out, Finding{
			Severity: SeverityInfo,
			Code:     "proxy_v2_firewall",
			Message: fmt.Sprintf(
				"PROXY protocol v2 is enabled for %s. larxy cannot verify this, but the backend port must be firewalled so that only larxy can reach it",
				strings.Join(proxyV2, ", ")),
			Advice: "Without that firewall rule any client can connect directly and forge its own source address, bypassing every IP rule you have configured here.",
		})
	}

	for _, in := range state.Instances {
		if !in.IsEnabled() {
			continue
		}
		res, probed := state.Health[in.Name]
		if !probed || !res.Known() || res.Healthy {
			continue
		}

		switch in.Forwarding {
		case router.ForwardProxyV2:
			out = append(out, Finding{
				Severity: SeverityError,
				Code:     "forwarding_mismatch",
				Instance: in.Name,
				Message: fmt.Sprintf(
					"instance %q uses PROXY protocol v2 and is not answering; a backend that does not expect the header drops the connection before it reads anything",
					in.Name),
				Advice: "In the backend's config/paper-global.yml set proxies.proxy-protocol: true and restart it. Spigot, Fabric and Forge have no built-in support and need a plugin or mod instead. If the backend cannot be configured for it, set forwarding to none.",
			})
		case router.ForwardBungeeLegacy:
			out = append(out, Finding{
				Severity: SeverityError,
				Code:     "forwarding_mismatch",
				Instance: in.Name,
				Message: fmt.Sprintf(
					"instance %q uses BungeeCord forwarding and is not answering; a backend without settings.bungeecord rejects the rewritten handshake",
					in.Name),
				Advice: "Set spigot.yml settings.bungeecord: true and server.properties online-mode=false (usually enforce-secure-profile=false too), then restart the backend. Note that this makes the backend stop verifying accounts.",
			})
		}
	}
	return out
}

// checkListeners reports listeners nothing outside this machine can reach.
func checkListeners(state State) []Finding {
	var loopback []string
	for _, bind := range state.Listeners {
		if isLoopbackBind(bind) {
			loopback = append(loopback, bind)
		}
	}
	if len(loopback) == 0 {
		return nil
	}
	return []Finding{{
		Severity: SeverityWarning,
		Code:     "listener_loopback",
		Message: fmt.Sprintf(
			"listener(s) %s are bound to loopback, so only this machine can reach them",
			strings.Join(loopback, ", ")),
		Advice: "Bind to 0.0.0.0:25565 (or the specific interface players reach) and restart larxy. Minecraft traffic is raw TCP and does not go through a reverse proxy.",
	}}
}

// checkEmpty reports a proxy with nothing to route, which is what a fresh install
// looks like and is worth saying out loud rather than leaving as silence.
func checkEmpty(state State) []Finding {
	switch {
	case len(state.Instances) == 0 && len(state.Routes) == 0:
		return []Finding{{
			Severity: SeverityInfo,
			Code:     "nothing_configured",
			Message:  "no instances and no routes are configured, so every connection is answered with the unmatched-host message",
			Advice:   "Create an instance for each backend server, then a route that maps a hostname to it.",
		}}
	case len(state.Routes) == 0:
		return []Finding{{
			Severity: SeverityInfo,
			Code:     "no_routes",
			Message:  "instances exist but no route maps a hostname to them, so nothing can be reached",
			Advice:   "Create a route and list the hostnames players will type.",
		}}
	default:
		return nil
	}
}

// isLoopbackBind reports whether a bind address reaches only this machine.
//
// An empty host, "0.0.0.0" and "::" all mean every interface, which is the opposite
// of what this looks for.
func isLoopbackBind(bind string) bool {
	host, _, err := net.SplitHostPort(bind)
	if err != nil || host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// firstLine trims a multi-line error down to its first line, so a finding stays one
// sentence.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return "no error reported"
	}
	return s
}
