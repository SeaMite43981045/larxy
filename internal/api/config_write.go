package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/SeaMite43981045/larxy/internal/configsvc"
	"github.com/SeaMite43981045/larxy/internal/router"
	"github.com/SeaMite43981045/larxy/internal/store"
)

// ConfigWriter is the write side of configuration.
//
// It is an interface so the API depends on what it needs rather than on the
// service, and so a test can supply a failing writer without a database.
type ConfigWriter interface {
	UpsertInstance(ctx context.Context, rec store.InstanceRecord) error
	DeleteInstance(ctx context.Context, name string) error
	UpsertRoute(ctx context.Context, rec store.RouteRecord) error
	DeleteRoute(ctx context.Context, name string) error
}

// instanceRequest is the body of an instance write.
//
// Every field is a pointer so that "absent" is distinguishable from "false" or
// "zero". Without that, a partial update could not avoid resetting a weight to 0
// or silently clearing a MOTD, and a client sending only {"enabled": false}
// would wipe the rest of the instance.
type instanceRequest struct {
	Name            *string `json:"name"`
	Address         *string `json:"address"`
	Enabled         *bool   `json:"enabled"`
	Weight          *int    `json:"weight"`
	Forwarding      *string `json:"forwarding"`
	Maintenance     *bool   `json:"maintenance"`
	MaintenanceMOTD *string `json:"maintenance_motd"`
	MOTDOverride    *string `json:"motd_override"`
}

type routeRequest struct {
	Name      *string   `json:"name"`
	Hosts     *[]string `json:"hosts"`
	Wildcards *[]string `json:"wildcards"`
	Instances *[]string `json:"instances"`
	LB        *string   `json:"lb"`

	// Access is a pointer to a pointer-free struct, so a request that omits it
	// leaves the stored rules alone while one that sends an empty object clears
	// them. Without that distinction, a panel that does not know about the field
	// would wipe it on every edit.
	Access *accessRequest `json:"access"`
}

// accessRequest is a route's own rules as the panel sends them.
type accessRequest struct {
	AllowIPs   *[]string `json:"allow_ips"`
	DenyIPs    *[]string `json:"deny_ips"`
	AllowNames *[]string `json:"allow_names"`
	DenyNames  *[]string `json:"deny_names"`
}

// recordFrom turns an instance in the running configuration back into a stored
// record, which is how an update can be partial: the existing values are the
// starting point.
func recordFrom(in *router.Instance) store.InstanceRecord {
	return store.InstanceRecord{
		Name:            in.Name,
		Address:         in.Address,
		Enabled:         in.IsEnabled(),
		Weight:          in.Weight,
		Forwarding:      string(in.Forwarding),
		Maintenance:     in.Maintenance,
		MaintenanceMOTD: in.MaintenanceMOTD,
		MOTDOverride:    in.MOTDOverride,
	}
}

func routeRecordFrom(r *router.Route) store.RouteRecord {
	return store.RouteRecord{
		Name:      r.Name,
		Hosts:     append([]string{}, r.Hosts...),
		Wildcards: append([]string{}, r.Wildcards...),
		Instances: append([]string{}, r.Instances...),
		LB:        r.LB,
		Access:    r.Access,
	}
}

func applyInstanceRequest(rec *store.InstanceRecord, req *instanceRequest) {
	if req.Address != nil {
		rec.Address = *req.Address
	}
	if req.Enabled != nil {
		rec.Enabled = *req.Enabled
	}
	if req.Weight != nil {
		rec.Weight = *req.Weight
	}
	if req.Forwarding != nil {
		rec.Forwarding = *req.Forwarding
	}
	if req.Maintenance != nil {
		rec.Maintenance = *req.Maintenance
	}
	if req.MaintenanceMOTD != nil {
		rec.MaintenanceMOTD = *req.MaintenanceMOTD
	}
	if req.MOTDOverride != nil {
		rec.MOTDOverride = *req.MOTDOverride
	}
}

func applyRouteRequest(rec *store.RouteRecord, req *routeRequest) {
	if req.Hosts != nil {
		rec.Hosts = *req.Hosts
	}
	if req.Wildcards != nil {
		rec.Wildcards = *req.Wildcards
	}
	if req.Instances != nil {
		rec.Instances = *req.Instances
	}
	if req.LB != nil {
		rec.LB = *req.LB
	}
	if req.Access != nil {
		// Each list is replaced only when it is present, so a panel edit that
		// touches one list cannot silently drop the others.
		if req.Access.AllowIPs != nil {
			rec.Access.AllowIPs = *req.Access.AllowIPs
		}
		if req.Access.DenyIPs != nil {
			rec.Access.DenyIPs = *req.Access.DenyIPs
		}
		if req.Access.AllowNames != nil {
			rec.Access.AllowNames = *req.Access.AllowNames
		}
		if req.Access.DenyNames != nil {
			rec.Access.DenyNames = *req.Access.DenyNames
		}
	}
}

// writeConfigError maps a configuration failure to a status the caller can act
// on. A validation failure is the caller's to fix (400); a database failure is
// not (500), and saying so keeps a bug here from looking like a bad request.
func (s *Server) writeConfigError(w http.ResponseWriter, err error) {
	var inUse *store.InUseError

	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, s.logger, http.StatusNotFound, "not found")

	case errors.As(err, &inUse):
		// The routes are returned as data, not just described in prose, so the
		// panel can link straight to what is in the way.
		writeJSON(w, s.logger, http.StatusConflict, map[string]any{
			"error": fmt.Sprintf("instance %q is still used by %d route(s)",
				inUse.Instance, len(inUse.Routes)),
			"instance": inUse.Instance,
			"routes":   inUse.Routes,
		})

	case errors.As(err, new(*store.UnknownInstanceError)),
		errors.As(err, new(*store.InvalidRuleError)),
		errors.As(err, new(*configsvc.ValidationError)):
		writeError(w, s.logger, http.StatusBadRequest, err.Error())

	default:
		s.logger.Error("configuration write failed", "error", err)
		writeError(w, s.logger, http.StatusInternalServerError,
			"the change could not be saved; see the server log")
	}
}

// respondInstances returns the resulting instance list, so a caller can refresh
// without a second request.
func (s *Server) respondInstances(w http.ResponseWriter, r *http.Request) {
	instances, _ := s.instanceViews(mustPrincipal(r))
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"instances": instances})
}

func (s *Server) respondRoutes(w http.ResponseWriter, r *http.Request) {
	routes, _ := s.routeViews(mustPrincipal(r))
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"routes": routes})
}

func (s *Server) requireWriter(w http.ResponseWriter) bool {
	if s.panel.writer() == nil {
		writeError(w, s.logger, http.StatusServiceUnavailable,
			"configuration is read-only in this process")
		return false
	}
	return true
}

func (s *Server) handleCreateInstance(w http.ResponseWriter, r *http.Request) {
	if !s.requireWriter(w) {
		return
	}
	// A scoped principal cannot create instances. The new one would fall
	// outside its own scope, so it could not then manage what it had just made.
	if !mustPrincipal(r).CanCreateInstance() {
		writeError(w, s.logger, http.StatusForbidden,
			"creating an instance requires instances.write without an instance scope")
		return
	}

	var req instanceRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Name == nil || *req.Name == "" {
		writeError(w, s.logger, http.StatusBadRequest, "name is required")
		return
	}
	if req.Address == nil || *req.Address == "" {
		writeError(w, s.logger, http.StatusBadRequest, "address is required")
		return
	}
	if _, exists := s.panel.table().Instance(*req.Name); exists {
		writeError(w, s.logger, http.StatusConflict,
			fmt.Sprintf("instance %q already exists", *req.Name))
		return
	}

	// A new instance is usable unless the request says otherwise.
	rec := store.InstanceRecord{
		Name:       *req.Name,
		Address:    *req.Address,
		Enabled:    true,
		Weight:     1,
		Forwarding: string(router.ForwardNone),
	}
	applyInstanceRequest(&rec, &req)

	if err := s.panel.writer().UpsertInstance(r.Context(), rec); err != nil {
		s.writeConfigError(w, err)
		return
	}
	s.respondInstances(w, r)
}

func (s *Server) handleUpdateInstance(w http.ResponseWriter, r *http.Request) {
	if !s.requireWriter(w) {
		return
	}
	name := r.PathValue("name")

	// Out of scope reads as missing, so a scoped operator cannot learn which
	// instances exist by watching which ones answer differently.
	existing, ok := s.panel.table().Instance(name)
	if !ok || !mustPrincipal(r).CanWriteInstance(name) {
		writeError(w, s.logger, http.StatusNotFound, fmt.Sprintf("no such instance: %s", name))
		return
	}

	var req instanceRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Name != nil && *req.Name != name {
		writeError(w, s.logger, http.StatusBadRequest,
			"an instance cannot be renamed: name must match the URL")
		return
	}

	rec := recordFrom(existing)
	applyInstanceRequest(&rec, &req)

	if err := s.panel.writer().UpsertInstance(r.Context(), rec); err != nil {
		s.writeConfigError(w, err)
		return
	}
	s.respondInstances(w, r)
}

func (s *Server) handleDeleteInstance(w http.ResponseWriter, r *http.Request) {
	if !s.requireWriter(w) {
		return
	}
	name := r.PathValue("name")
	if !mustPrincipal(r).CanWriteInstance(name) {
		writeError(w, s.logger, http.StatusNotFound, fmt.Sprintf("no such instance: %s", name))
		return
	}
	if err := s.panel.writer().DeleteInstance(r.Context(), name); err != nil {
		s.writeConfigError(w, err)
		return
	}
	s.respondInstances(w, r)
}

func (s *Server) handleCreateRoute(w http.ResponseWriter, r *http.Request) {
	if !s.requireWriter(w) {
		return
	}

	var req routeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Name == nil || *req.Name == "" {
		writeError(w, s.logger, http.StatusBadRequest, "name is required")
		return
	}
	if req.Hosts == nil && req.Wildcards == nil {
		writeError(w, s.logger, http.StatusBadRequest, "at least one host or wildcard is required")
		return
	}
	if req.Instances == nil || len(*req.Instances) == 0 {
		writeError(w, s.logger, http.StatusBadRequest, "at least one instance is required")
		return
	}
	// A route may only be pointed at instances the principal can see; otherwise
	// a scoped user could redirect traffic for an instance they do not control.
	if !mustPrincipal(r).CanWriteRoute(*req.Instances) {
		writeError(w, s.logger, http.StatusForbidden,
			"you cannot point a route at instances outside your scope")
		return
	}
	if _, exists := s.panel.table().ByName(*req.Name); exists {
		writeError(w, s.logger, http.StatusConflict,
			fmt.Sprintf("route %q already exists", *req.Name))
		return
	}

	rec := store.RouteRecord{Name: *req.Name}
	applyRouteRequest(&rec, &req)

	if err := s.panel.writer().UpsertRoute(r.Context(), rec); err != nil {
		s.writeConfigError(w, err)
		return
	}
	s.respondRoutes(w, r)
}

func (s *Server) handleUpdateRoute(w http.ResponseWriter, r *http.Request) {
	if !s.requireWriter(w) {
		return
	}
	name := r.PathValue("name")

	existing, ok := s.panel.table().ByName(name)
	if !ok || !mustPrincipal(r).CanWriteRoute(existing.Instances) {
		writeError(w, s.logger, http.StatusNotFound, fmt.Sprintf("no such route: %s", name))
		return
	}

	var req routeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Name != nil && *req.Name != name {
		writeError(w, s.logger, http.StatusBadRequest,
			"a route cannot be renamed: name must match the URL")
		return
	}

	rec := routeRecordFrom(existing)
	applyRouteRequest(&rec, &req)

	// The targets may have changed, so the new list is checked too: otherwise a
	// scoped user could edit a route into pointing somewhere they cannot reach.
	if !mustPrincipal(r).CanWriteRoute(rec.Instances) {
		writeError(w, s.logger, http.StatusForbidden,
			"you cannot point a route at instances outside your scope")
		return
	}

	if err := s.panel.writer().UpsertRoute(r.Context(), rec); err != nil {
		s.writeConfigError(w, err)
		return
	}
	s.respondRoutes(w, r)
}

func (s *Server) handleDeleteRoute(w http.ResponseWriter, r *http.Request) {
	if !s.requireWriter(w) {
		return
	}
	name := r.PathValue("name")
	route, ok := s.panel.table().ByName(name)
	if !ok || !mustPrincipal(r).CanWriteRoute(route.Instances) {
		writeError(w, s.logger, http.StatusNotFound, fmt.Sprintf("no such route: %s", name))
		return
	}
	if err := s.panel.writer().DeleteRoute(r.Context(), name); err != nil {
		s.writeConfigError(w, err)
		return
	}
	s.respondRoutes(w, r)
}
