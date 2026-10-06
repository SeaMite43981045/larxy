// Package configsvc owns the write side of larxy's configuration.
//
// Configuration lives in SQLite rather than the config file, because the panel
// edits it at runtime. The file is now only a seed for a fresh database.
//
// Every change goes through one path: apply it inside a transaction, read the
// configuration the change would produce, build a routing table from that, and
// commit only if the table is valid. Two consequences matter. Invalid
// configuration can never reach the data plane, and the validation is the same
// code the router uses at startup, so the rules cannot drift apart.
package configsvc

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/SeaMite43981045/larxy/internal/router"
	"github.com/SeaMite43981045/larxy/internal/store"
)

// ValidationError reports that a change would produce an invalid configuration.
//
// It is a type rather than a plain error so the API can tell "you asked for
// something impossible" (400) apart from "the database broke" (500).
type ValidationError struct{ Err error }

func (e *ValidationError) Error() string { return e.Err.Error() }
func (e *ValidationError) Unwrap() error { return e.Err }

// Service applies configuration changes and publishes the resulting routing
// table.
type Service struct {
	store  *store.Store
	holder *router.Holder
	logger *slog.Logger
}

// New builds a service around a store and the holder the data plane reads.
func New(st *store.Store, holder *router.Holder, logger *slog.Logger) *Service {
	return &Service{store: st, holder: holder, logger: logger}
}

// Table returns the routing table the data plane and the panel are using.
func (s *Service) Table() *router.Table { return s.holder.Get() }

// Build converts stored records into a routing table.
//
// It is exported so callers can validate a proposed change without applying it,
// and so the same conversion is used everywhere.
func Build(instances []store.InstanceRecord, routes []store.RouteRecord) (*router.Table, error) {
	ri := make([]router.Instance, 0, len(instances))
	for _, rec := range instances {
		enabled := rec.Enabled
		ri = append(ri, router.Instance{
			Name:            rec.Name,
			Address:         rec.Address,
			Enabled:         &enabled,
			Weight:          rec.Weight,
			Forwarding:      router.ForwardingMode(rec.Forwarding),
			Maintenance:     rec.Maintenance,
			MaintenanceMOTD: rec.MaintenanceMOTD,
			MOTDOverride:    rec.MOTDOverride,
		})
	}

	rr := make([]router.Route, 0, len(routes))
	for _, rec := range routes {
		rr = append(rr, router.Route{
			Name:      rec.Name,
			Hosts:     rec.Hosts,
			Wildcards: rec.Wildcards,
			Instances: rec.Instances,
			LB:        rec.LB,
			Access:    rec.Access,
		})
	}

	return router.NewTable(ri, rr)
}

// FromConfig converts the configuration file's shape into stored records.
//
// The file predates the database, so an existing deployment's routes have to be
// expressible in the stored form before they can be seeded.
func FromConfig(instances []router.Instance, routes []router.Route) ([]store.InstanceRecord, []store.RouteRecord) {
	ri := make([]store.InstanceRecord, 0, len(instances))
	for _, in := range instances {
		ri = append(ri, store.InstanceRecord{
			Name:            in.Name,
			Address:         in.Address,
			Enabled:         in.IsEnabled(),
			Weight:          in.Weight,
			Forwarding:      string(in.Forwarding),
			Maintenance:     in.Maintenance,
			MaintenanceMOTD: in.MaintenanceMOTD,
			MOTDOverride:    in.MOTDOverride,
		})
	}

	rr := make([]store.RouteRecord, 0, len(routes))
	for _, r := range routes {
		rr = append(rr, store.RouteRecord{
			Name:      r.Name,
			Hosts:     r.Hosts,
			Wildcards: r.Wildcards,
			Instances: r.Instances,
			LB:        r.LB,
			Access:    r.Access,
		})
	}
	return ri, rr
}

// Reload rebuilds the routing table from the database and publishes it.
//
// Called at startup and after any change made outside this package.
func (s *Service) Reload(ctx context.Context) error {
	instances, routes, err := store.LoadConfig(ctx, s.store.DB())
	if err != nil {
		return err
	}
	table, err := Build(instances, routes)
	if err != nil {
		return err
	}
	s.holder.Set(table)
	return nil
}

// SeedFromFile fills an empty database from the configuration file.
//
// Only an empty database is seeded: once the panel has been used, the database is
// the source of truth and re-applying the file would silently undo edits.
func (s *Service) SeedFromFile(ctx context.Context, instances []store.InstanceRecord, routes []store.RouteRecord) (bool, error) {
	existing, existingRoutes, err := store.CountConfig(ctx, s.store.DB())
	if err != nil {
		return false, err
	}
	if existing > 0 || existingRoutes > 0 {
		return false, nil
	}
	if len(instances) == 0 && len(routes) == 0 {
		return false, nil
	}

	err = s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for _, rec := range instances {
			if err := store.UpsertInstance(ctx, tx, rec); err != nil {
				return err
			}
		}
		for _, rec := range routes {
			if err := store.UpsertRoute(ctx, tx, rec); err != nil {
				return err
			}
		}
		_, err := validateInTx(ctx, tx)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("seed configuration: %w", err)
	}
	return true, nil
}

// UpsertInstance creates or updates an instance, then republishes the table.
func (s *Service) UpsertInstance(ctx context.Context, rec store.InstanceRecord) error {
	return s.apply(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return store.UpsertInstance(ctx, tx, rec)
	}, "upsert instance", "instance", rec.Name)
}

// DeleteInstance removes an instance, refusing while a route still uses it.
func (s *Service) DeleteInstance(ctx context.Context, name string) error {
	return s.apply(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return store.DeleteInstance(ctx, tx, name)
	}, "delete instance", "instance", name)
}

// UpsertRoute creates or updates a route, then republishes the table.
func (s *Service) UpsertRoute(ctx context.Context, rec store.RouteRecord) error {
	return s.apply(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return store.UpsertRoute(ctx, tx, rec)
	}, "upsert route", "route", rec.Name)
}

// DeleteRoute removes a route.
func (s *Service) DeleteRoute(ctx context.Context, name string) error {
	return s.apply(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return store.DeleteRoute(ctx, tx, name)
	}, "delete route", "route", name)
}

// apply runs a change and swaps the routing table only once the change is
// committed and the resulting configuration is known to be valid.
//
// The table is built first and published last, so a failed change leaves both the
// database and the running configuration exactly as they were.
func (s *Service) apply(
	ctx context.Context,
	change func(ctx context.Context, tx *sql.Tx) error,
	action, kind, name string,
) error {
	var built *router.Table

	err := s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := change(ctx, tx); err != nil {
			return err
		}
		table, err := validateInTx(ctx, tx)
		if err != nil {
			return err
		}
		built = table
		return nil
	})
	if err != nil {
		return err
	}

	s.holder.Set(built)
	s.logger.Info("configuration changed", "action", action, kind, name)
	return nil
}

// validateInTx reads the configuration inside the transaction and builds a table
// from it, which is what rejects an invalid change before it is committed.
func validateInTx(ctx context.Context, tx *sql.Tx) (*router.Table, error) {
	instances, routes, err := store.LoadConfig(ctx, tx)
	if err != nil {
		return nil, err
	}
	table, err := Build(instances, routes)
	if err != nil {
		return nil, &ValidationError{Err: err}
	}
	return table, nil
}
