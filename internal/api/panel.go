package api

import (
	"github.com/SeaMite43981045/larxy/internal/access"
	"net/http"
	"time"

	"github.com/SeaMite43981045/larxy/internal/health"
	"github.com/SeaMite43981045/larxy/internal/proxy"
	"github.com/SeaMite43981045/larxy/internal/rbac"
	"github.com/SeaMite43981045/larxy/internal/router"
)

// PanelData is the read side of the data plane, as the panel sees it.
//
// Everything is a function rather than a value because the data plane swaps its
// routing table when configuration changes; holding a reference would serve
// stale routing to the panel and make "did my edit take effect?" unanswerable.
type PanelData struct {
	Table     func() *router.Table
	Sessions  func() []proxy.LiveConn
	Totals    func() proxy.Totals
	Listeners func() []string
	// Health returns the last probe of every instance by name. Instances that
	// have not been probed yet are absent rather than present-and-healthy.
	Health func() map[string]health.Result

	// Writer applies configuration changes. nil means this process cannot write
	// configuration at all, which the write endpoints report rather than failing
	// in some less obvious way.
	Writer ConfigWriter
}

func (p *PanelData) writer() ConfigWriter {
	if p == nil {
		return nil
	}
	return p.Writer
}

func (p *PanelData) table() *router.Table {
	if p == nil || p.Table == nil {
		return nil
	}
	return p.Table()
}

func (p *PanelData) sessions() []proxy.LiveConn {
	if p == nil || p.Sessions == nil {
		return nil
	}
	return p.Sessions()
}

func (p *PanelData) totals() proxy.Totals {
	if p == nil || p.Totals == nil {
		return proxy.Totals{}
	}
	return p.Totals()
}

func (p *PanelData) listeners() []string {
	if p == nil || p.Listeners == nil {
		return []string{}
	}
	return p.Listeners()
}

func (p *PanelData) health() map[string]health.Result {
	if p == nil || p.Health == nil {
		return nil
	}
	return p.Health()
}

// HealthView is an instance's last probe, shaped for the panel.
//
// Known is separate from Healthy on purpose: before the first probe finishes
// there is no answer, and reporting "healthy" for an unchecked backend is how a
// dead server looks fine.
type HealthView struct {
	Known     bool       `json:"known"`
	Healthy   bool       `json:"healthy"`
	LatencyMS int        `json:"latency_ms,omitempty"`
	Error     string     `json:"error,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`

	BackendVersion  string `json:"backend_version,omitempty"`
	BackendProtocol *int32 `json:"backend_protocol,omitempty"`
	BackendMOTD     string `json:"backend_motd,omitempty"`
	BackendPlayers  *int   `json:"backend_players,omitempty"`
	BackendMax      *int   `json:"backend_max_players,omitempty"`
}

func healthView(res health.Result, found bool) HealthView {
	if !found || !res.Known() {
		return HealthView{}
	}
	at := res.CheckedAt
	return HealthView{
		Known:           true,
		Healthy:         res.Healthy,
		LatencyMS:       res.LatencyMS,
		Error:           res.Error,
		CheckedAt:       &at,
		BackendVersion:  res.Version,
		BackendProtocol: &res.Protocol,
		BackendMOTD:     res.MOTD,
		BackendPlayers:  &res.Players,
		BackendMax:      &res.MaxPlayers,
	}
}

// visibleSessions drops connections belonging to instances outside the
// principal's scope.
//
// This matters beyond tidiness: the dashboard totals are a sum, and a scoped
// principal reading an unscoped sum could infer how much traffic the instances
// they cannot see are carrying. Filtering the inputs is what makes a scope mean
// something on a page that only shows aggregates.
func visibleSessions(p *rbac.Principal, sessions []proxy.LiveConn) []proxy.LiveConn {
	if p.AllInstances() {
		return sessions
	}
	out := make([]proxy.LiveConn, 0, len(sessions))
	for _, conn := range sessions {
		// An unrouted connection has no instance yet, so it cannot be attributed
		// to a scope and is left out.
		if conn.Instance != "" && p.InScope(conn.Instance) {
			out = append(out, conn)
		}
	}
	return out
}

// counters are the live figures attached to an instance or a route.
type counters struct {
	Connections int   `json:"connections"`
	Players     int   `json:"players"`
	BytesUp     int64 `json:"bytes_up"`
	BytesDown   int64 `json:"bytes_down"`
}

// aggregate folds live sessions by instance name and by route name.
//
// A connection that has not been routed yet — it is still sending its handshake —
// counts towards the totals but belongs to no instance, which is why the totals
// are accumulated separately rather than summed from the two maps.
func aggregate(sessions []proxy.LiveConn) (byInstance, byRoute map[string]*counters, total counters) {
	byInstance = make(map[string]*counters)
	byRoute = make(map[string]*counters)

	for _, s := range sessions {
		total.Connections++
		if s.PlayerName != "" {
			total.Players++
		}
		total.BytesUp += s.BytesUp
		total.BytesDown += s.BytesDown

		if s.Instance != "" {
			c := byInstance[s.Instance]
			if c == nil {
				c = &counters{}
				byInstance[s.Instance] = c
			}
			c.Connections++
			if s.PlayerName != "" {
				c.Players++
			}
			c.BytesUp += s.BytesUp
			c.BytesDown += s.BytesDown
		}

		if s.Route != "" {
			c := byRoute[s.Route]
			if c == nil {
				c = &counters{}
				byRoute[s.Route] = c
			}
			c.Connections++
			if s.PlayerName != "" {
				c.Players++
			}
			c.BytesUp += s.BytesUp
			c.BytesDown += s.BytesDown
		}
	}
	return byInstance, byRoute, total
}

// InstanceView is an instance plus the live figures the panel shows next to it.
type InstanceView struct {
	Name            string `json:"name"`
	Address         string `json:"address"`
	Enabled         bool   `json:"enabled"`
	Weight          int    `json:"weight"`
	Forwarding      string `json:"forwarding"`
	Maintenance     bool   `json:"maintenance"`
	MaintenanceMOTD string `json:"maintenance_motd"`
	MOTDOverride    string `json:"motd_override"`

	counters
	// Routes names the routes that can send players here, which is what an
	// operator needs before disabling or re-addressing an instance.
	Routes []string `json:"routes"`

	// Health is the backend's own last server list ping, so the panel can show
	// "is it up" next to "are players on it".
	Health HealthView `json:"health"`
}

// RouteView is a route plus its live figures.
type RouteView struct {
	Name      string   `json:"name"`
	Hosts     []string `json:"hosts"`
	Wildcards []string `json:"wildcards"`
	Instances []string `json:"instances"`
	LB        string   `json:"lb"`
	// Access is the route's own rules, sent so the editor can show them. A native
	// field rather than a nested one, because it is also what the write path
	// accepts.
	Access access.Rules `json:"access"`

	counters
	// EnabledInstances counts instances that are currently able to receive
	// players, so a route with everything disabled is visible as such.
	EnabledInstances int `json:"enabled_instances"`
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func (s *Server) instanceViews(actor *rbac.Principal) ([]InstanceView, map[string]*counters) {
	table := s.panel.table()
	if table == nil {
		return []InstanceView{}, nil
	}
	byInstance, _, _ := aggregate(visibleSessions(actor, s.panel.sessions()))
	probes := s.panel.health()

	// Which routes use which instances, so the detail page can warn before an
	// instance is disabled out from under a live route.
	users := make(map[string][]string)
	for _, r := range table.Routes() {
		for _, name := range r.Instances {
			users[name] = append(users[name], r.Name)
		}
	}

	instances := table.Instances()
	out := make([]InstanceView, 0, len(instances))
	for _, in := range instances {
		// Out-of-scope instances are omitted rather than shown as restricted: a
		// scoped operator should not be able to enumerate what they cannot touch.
		if !actor.InScope(in.Name) {
			continue
		}
		view := InstanceView{
			Name:            in.Name,
			Address:         in.Address,
			Enabled:         in.IsEnabled(),
			Weight:          in.Weight,
			Forwarding:      string(in.Forwarding),
			Maintenance:     in.Maintenance,
			MaintenanceMOTD: in.MaintenanceMOTD,
			MOTDOverride:    in.MOTDOverride,
			Routes:          nonNilStrings(users[in.Name]),
		}
		if c := byInstance[in.Name]; c != nil {
			view.counters = *c
		}
		res, found := probes[in.Name]
		view.Health = healthView(res, found)
		out = append(out, view)
	}
	return out, byInstance
}

func (s *Server) routeViews(actor *rbac.Principal) ([]RouteView, map[string]*counters) {
	table := s.panel.table()
	if table == nil {
		return []RouteView{}, nil
	}
	_, byRoute, _ := aggregate(visibleSessions(actor, s.panel.sessions()))

	routes := table.Routes()
	out := make([]RouteView, 0, len(routes))
	for _, r := range routes {
		// Every instance the route points at must be in scope. A partly visible
		// route would invite edits that are then refused, so it is hidden whole.
		if !actor.CanSeeRoute(r.Instances) {
			continue
		}
		view := RouteView{
			Name:      r.Name,
			Hosts:     nonNilStrings(r.Hosts),
			Wildcards: nonNilStrings(r.Wildcards),
			Instances: nonNilStrings(r.Instances),
			LB:        r.LB,
			// Empty lists rather than null, so the editor can bind to them without a
			// nil check on every field.
			Access: access.Rules{
				AllowIPs:   nonNilStrings(r.Access.AllowIPs),
				DenyIPs:    nonNilStrings(r.Access.DenyIPs),
				AllowNames: nonNilStrings(r.Access.AllowNames),
				DenyNames:  nonNilStrings(r.Access.DenyNames),
			},
			EnabledInstances: len(table.RouteInstances(r)),
		}
		if c := byRoute[r.Name]; c != nil {
			view.counters = *c
		}
		out = append(out, view)
	}
	return out, byRoute
}

func (s *Server) handleInstances(w http.ResponseWriter, r *http.Request) {
	instances, _ := s.instanceViews(mustPrincipal(r))
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"instances": instances})
}

func (s *Server) handleInstance(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	table := s.panel.table()
	if table == nil {
		writeError(w, s.logger, http.StatusNotFound, "no such instance: "+name)
		return
	}
	// Out of scope is reported as missing rather than forbidden: answering
	// "forbidden" would confirm that an instance the principal may not know about
	// exists at all.
	actor := mustPrincipal(r)
	instance, ok := table.Instance(name)
	if !ok || !actor.InScope(instance.Name) {
		writeError(w, s.logger, http.StatusNotFound, "no such instance: "+name)
		return
	}

	byInstance, _, _ := aggregate(visibleSessions(actor, s.panel.sessions()))

	view := InstanceView{
		Name:            instance.Name,
		Address:         instance.Address,
		Enabled:         instance.IsEnabled(),
		Weight:          instance.Weight,
		Forwarding:      string(instance.Forwarding),
		Maintenance:     instance.Maintenance,
		MaintenanceMOTD: instance.MaintenanceMOTD,
		MOTDOverride:    instance.MOTDOverride,
	}
	if c := byInstance[instance.Name]; c != nil {
		view.counters = *c
	}
	probes := s.panel.health()
	res, found := probes[instance.Name]
	view.Health = healthView(res, found)

	for _, r := range table.Routes() {
		for _, ref := range r.Instances {
			if ref == instance.Name {
				view.Routes = append(view.Routes, r.Name)
				break
			}
		}
	}
	view.Routes = nonNilStrings(view.Routes)

	// The players currently on this instance, which is the reason the instance
	// page exists at all.
	players := make([]proxy.LiveConn, 0, view.Connections)
	for _, conn := range visibleSessions(actor, s.panel.sessions()) {
		if conn.Instance == instance.Name {
			players = append(players, conn)
		}
	}

	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"instance": view,
		"players":  players,
	})
}

func (s *Server) handleRoutes(w http.ResponseWriter, r *http.Request) {
	routes, _ := s.routeViews(mustPrincipal(r))
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"routes": routes})
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"sessions": nonNilSessions(visibleSessions(mustPrincipal(r), s.panel.sessions())),
	})
}

func nonNilSessions(in []proxy.LiveConn) []proxy.LiveConn {
	if in == nil {
		return []proxy.LiveConn{}
	}
	return in
}

type overviewResponse struct {
	Version       string   `json:"version"`
	UptimeSeconds int64    `json:"uptime_seconds"`
	Listeners     []string `json:"listeners"`
	Instances     int      `json:"instances"`
	Routes        int      `json:"routes"`

	// InstancesKnown counts instances that have been probed at least once, and
	// InstancesHealthy how many of those answered. The dashboard shows "2 / 3"
	// from these, and shows nothing until Known is non-zero.
	InstancesKnown   int `json:"instances_known"`
	InstancesHealthy int `json:"instances_healthy"`

	counters
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	table := s.panel.table()
	actor := mustPrincipal(r)

	// Counted through the same scope rules as the lists. Counting the table
	// directly would tell a scoped account how many instances exist while showing
	// it only the ones it may see, which is the inference the scope exists to
	// prevent.
	instanceCount, routeCount := 0, 0
	if table != nil {
		instances, _ := s.instanceViews(actor)
		routes, _ := s.routeViews(actor)
		instanceCount = len(instances)
		routeCount = len(routes)
	}

	_, _, total := aggregate(visibleSessions(actor, s.panel.sessions()))

	// The registry total is authoritative for connections — it also counts
	// connections that have not been routed yet, which the per-route fold cannot
	// see — but only for an unrestricted principal. For a scoped one it would
	// include connections to instances they cannot see.
	if actor.AllInstances() {
		if reg := s.panel.totals(); reg.Connections > total.Connections {
			total.Connections = reg.Connections
		}
	}

	known, healthy := 0, 0
	for name, res := range s.panel.health() {
		if !res.Known() || !actor.InScope(name) {
			continue
		}
		known++
		if res.Healthy {
			healthy++
		}
	}

	writeJSON(w, s.logger, http.StatusOK, overviewResponse{
		Version:          s.version,
		UptimeSeconds:    int64(s.now().Sub(s.started).Seconds()),
		Listeners:        s.panel.listeners(),
		Instances:        instanceCount,
		Routes:           routeCount,
		InstancesKnown:   known,
		InstancesHealthy: healthy,
		counters:         total,
	})
}
