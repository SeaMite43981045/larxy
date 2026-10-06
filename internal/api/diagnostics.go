package api

import (
	"net/http"
	"time"

	"github.com/SeaMite43981045/larxy/internal/diag"
	"github.com/SeaMite43981045/larxy/internal/router"
)

// handleDiagnostics runs the configuration self-check.
//
// It exists because several of the ways this proxy can be misconfigured produce a
// working panel and a broken server list. A green dashboard is not evidence that
// players can connect, and this is what says so.
func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	table := s.panel.table()
	if table == nil {
		// No table yet means the process is still starting. An empty list is the
		// honest answer; a finding about it would be noise on every load.
		writeJSON(w, s.logger, http.StatusOK, map[string]any{
			"findings":   []diag.Finding{},
			"checked_at": time.Now(),
		})
		return
	}

	findings := diag.Check(diag.State{
		Instances: table.Instances(),
		Routes:    table.Routes(),
		// The same resolver the data plane uses, so a check cannot disagree with
		// routing about which instances are in rotation.
		RouteInstances: table.RouteInstances,
		Health:         s.panel.health(),
		Listeners:      s.panel.listeners(),
	})

	findings = s.visibleFindings(r, table, findings)

	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"findings":   findings,
		"checked_at": time.Now(),
	})
}

// visibleFindings drops findings about instances outside the account's scope.
//
// A finding names what is wrong, so one about a backend the account cannot see would
// leak both its existence and its state. The dashboard aggregates only what is in
// scope, and this is the same rule applied to its warnings.
func (s *Server) visibleFindings(r *http.Request, table *router.Table, findings []diag.Finding) []diag.Finding {
	principal := mustPrincipal(r)
	if principal.AllInstances() {
		return findings
	}

	// A route finding has to be judged by every instance the route names, because
	// that is what makes the route visible at all.
	routeInstances := make(map[string][]string)
	for _, route := range table.Routes() {
		routeInstances[route.Name] = route.Instances
	}

	kept := findings[:0]
	for _, finding := range findings {
		switch {
		case finding.Instance != "":
			if principal.InScope(finding.Instance) {
				kept = append(kept, finding)
			}
		case finding.Route != "":
			if principal.CanSeeRoute(routeInstances[finding.Route]) {
				kept = append(kept, finding)
			}
		default:
			// A finding about the proxy as a whole, such as a loopback listener.
			// It names no backend, so it is safe to show.
			kept = append(kept, finding)
		}
	}
	return kept
}
