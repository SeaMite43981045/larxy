package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/SeaMite43981045/larxy/internal/access"
	"strings"
	"time"
)

// InstanceRecord is a backend server as stored. It is deliberately separate from
// router.Instance: this one is the persisted shape, and the data plane's copy is
// the validated, immutable one the router builds.
type InstanceRecord struct {
	Name            string
	Address         string
	Enabled         bool
	Weight          int
	Forwarding      string
	Maintenance     bool
	MaintenanceMOTD string
	MOTDOverride    string
}

// RouteRecord is a routing rule as stored. Hosts and instances are slices so the
// caller never has to know about the join tables.
type RouteRecord struct {
	Name      string
	Hosts     []string
	Wildcards []string
	Instances []string
	LB        string
	Access    access.Rules
}

// Querier is the subset of database/sql that these functions need, so the same
// code runs inside a transaction and outside one.
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// InvalidRuleError reports that a route's access rules cannot be parsed.
//
// It is a type rather than a plain error so the API can answer 400. A rule the
// caller typed wrong is the caller's to fix; reporting it as a server fault sends
// them looking for a bug that is not there.
type InvalidRuleError struct {
	Route string
	Err   error
}

func (e *InvalidRuleError) Error() string {
	return fmt.Sprintf("route %q access rules: %v", e.Route, e.Err)
}

func (e *InvalidRuleError) Unwrap() error { return e.Err }

// InUseError reports that an instance cannot be deleted because routes still
// reference it. Carrying the names lets the panel say which ones.
type InUseError struct {
	Instance string
	Routes   []string
}

func (e *InUseError) Error() string {
	return fmt.Sprintf("instance %q is used by %d route(s)", e.Instance, len(e.Routes))
}

// UnknownInstanceError reports that a route references an instance that does
// not exist.
//
// The foreign key on route_instances already refuses this, but it surfaces as an
// opaque database error. Checking first lets the caller be told which name was
// wrong, and keeps a fixable mistake from looking like a server fault.
type UnknownInstanceError struct {
	Route   string
	Missing []string
}

func (e *UnknownInstanceError) Error() string {
	return fmt.Sprintf("route %q references unknown instance(s): %s",
		e.Route, strings.Join(e.Missing, ", "))
}

// Tx runs fn in a transaction, committing only when fn returns nil.
//
// Configuration changes use this so that a change which would leave the routing
// table invalid can be rolled back: validation happens inside the transaction,
// after the change is applied, against the configuration the change would
// produce.
func (s *Store) Tx(ctx context.Context, fn func(ctx context.Context, tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(ctx, tx); err != nil {
		// The rollback error is not interesting if the caller already failed.
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// CountConfig reports how many instances and routes exist, which drives the
// decision to seed the database from the configuration file.
func CountConfig(ctx context.Context, q Querier) (instances, routes int, err error) {
	if err := q.QueryRowContext(ctx, `SELECT COUNT(1) FROM instances`).Scan(&instances); err != nil {
		return 0, 0, fmt.Errorf("count instances: %w", err)
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(1) FROM routes`).Scan(&routes); err != nil {
		return 0, 0, fmt.Errorf("count routes: %w", err)
	}
	return instances, routes, nil
}

// LoadConfig reads the whole configuration in one go.
//
// The configuration is read whole rather than queried in pieces, because every
// consumer — the router, the panel, the health checker — needs the complete
// picture, and a partially updated view would be worse than a slightly slower
// read.
//
// Note for future queries: the pool is capped at one connection, so a nested
// query must not be issued while an outer *sql.Rows is still open. It would wait
// for the connection the outer query is holding and deadlock. That is why the
// route loop closes its cursor before fetching each route's hosts.
func LoadConfig(ctx context.Context, q Querier) ([]InstanceRecord, []RouteRecord, error) {
	instances, err := loadInstances(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	routes, err := loadRoutes(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	return instances, routes, nil
}

func loadInstances(ctx context.Context, q Querier) ([]InstanceRecord, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT name, address, enabled, weight, forwarding, maintenance, maintenance_motd, motd_override
		  FROM instances
		 ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("load instances: %w", err)
	}
	defer rows.Close()

	out := []InstanceRecord{}
	for rows.Next() {
		var (
			rec     InstanceRecord
			enabled int
			maint   int
		)
		if err := rows.Scan(&rec.Name, &rec.Address, &enabled, &rec.Weight, &rec.Forwarding,
			&maint, &rec.MaintenanceMOTD, &rec.MOTDOverride); err != nil {
			return nil, fmt.Errorf("scan instance: %w", err)
		}
		rec.Enabled = enabled != 0
		rec.Maintenance = maint != 0
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load instances: %w", err)
	}
	return out, nil
}

func loadRoutes(ctx context.Context, q Querier) ([]RouteRecord, error) {
	rows, err := q.QueryContext(ctx, `SELECT name, lb FROM routes ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("load routes: %w", err)
	}
	defer rows.Close()

	var records []RouteRecord
	for rows.Next() {
		var rec RouteRecord
		if err := rows.Scan(&rec.Name, &rec.LB); err != nil {
			return nil, fmt.Errorf("scan route: %w", err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load routes: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("load routes: %w", err)
	}

	for i := range records {
		hosts, wildcards, err := loadRouteHosts(ctx, q, records[i].Name)
		if err != nil {
			return nil, err
		}
		targets, err := loadRouteInstances(ctx, q, records[i].Name)
		if err != nil {
			return nil, err
		}
		// Read after the outer rows are closed, like the two above: the driver holds a
		// single connection, so a query nested inside an open result set deadlocks.
		rules, err := loadRouteRules(ctx, q, records[i].Name)
		if err != nil {
			return nil, err
		}
		records[i].Hosts = hosts
		records[i].Wildcards = wildcards
		records[i].Instances = targets
		records[i].Access = rules
	}
	return records, nil
}

// loadRouteRules reads a route's own access rules, grouped by kind.
func loadRouteRules(ctx context.Context, q Querier, route string) (access.Rules, error) {
	rules := access.Rules{
		AllowIPs:   []string{},
		DenyIPs:    []string{},
		AllowNames: []string{},
		DenyNames:  []string{},
	}

	rows, err := q.QueryContext(ctx,
		`SELECT kind, value FROM route_rules WHERE route_name = ? ORDER BY kind, position`, route)
	if err != nil {
		return rules, fmt.Errorf("load rules for route %q: %w", route, err)
	}
	defer rows.Close()

	for rows.Next() {
		var kind, value string
		if err := rows.Scan(&kind, &value); err != nil {
			return rules, fmt.Errorf("scan rule for route %q: %w", route, err)
		}
		switch kind {
		case "allow_ip":
			rules.AllowIPs = append(rules.AllowIPs, value)
		case "deny_ip":
			rules.DenyIPs = append(rules.DenyIPs, value)
		case "allow_name":
			rules.AllowNames = append(rules.AllowNames, value)
		case "deny_name":
			rules.DenyNames = append(rules.DenyNames, value)
		default:
			// An unknown kind means a newer version wrote it, or someone edited the
			// database. Refusing to start would be worse than ignoring a rule this
			// build cannot enforce, but it must not be silent.
			return rules, fmt.Errorf("route %q has an unknown rule kind %q", route, kind)
		}
	}
	if err := rows.Err(); err != nil {
		return rules, fmt.Errorf("load rules for route %q: %w", route, err)
	}
	return rules, nil
}

func loadRouteHosts(ctx context.Context, q Querier, route string) (hosts, wildcards []string, err error) {
	rows, err := q.QueryContext(ctx,
		`SELECT kind, host FROM route_hosts WHERE route_name = ? ORDER BY position`, route)
	if err != nil {
		return nil, nil, fmt.Errorf("load hosts for route %q: %w", route, err)
	}
	defer rows.Close()

	hosts, wildcards = []string{}, []string{}
	for rows.Next() {
		var kind, host string
		if err := rows.Scan(&kind, &host); err != nil {
			return nil, nil, fmt.Errorf("scan host for route %q: %w", route, err)
		}
		if kind == "wildcard" {
			wildcards = append(wildcards, host)
		} else {
			hosts = append(hosts, host)
		}
	}
	return hosts, wildcards, rows.Err()
}

func loadRouteInstances(ctx context.Context, q Querier, route string) ([]string, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT instance_name FROM route_instances WHERE route_name = ? ORDER BY position`, route)
	if err != nil {
		return nil, fmt.Errorf("load instances for route %q: %w", route, err)
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan instance for route %q: %w", route, err)
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// UpsertInstance creates or replaces an instance.
func UpsertInstance(ctx context.Context, q Querier, rec InstanceRecord) error {
	now := time.Now().Unix()
	_, err := q.ExecContext(ctx, `
		INSERT INTO instances
			(name, address, enabled, weight, forwarding, maintenance, maintenance_motd, motd_override, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			address          = excluded.address,
			enabled          = excluded.enabled,
			weight           = excluded.weight,
			forwarding       = excluded.forwarding,
			maintenance      = excluded.maintenance,
			maintenance_motd = excluded.maintenance_motd,
			motd_override    = excluded.motd_override,
			updated_at       = excluded.updated_at`,
		rec.Name, rec.Address, boolToInt(rec.Enabled), rec.Weight, rec.Forwarding,
		boolToInt(rec.Maintenance), rec.MaintenanceMOTD, rec.MOTDOverride, now, now)
	if err != nil {
		return fmt.Errorf("upsert instance %q: %w", rec.Name, err)
	}
	return nil
}

// RoutesUsingInstance names the routes that would break if the instance went
// away. The panel shows them, so "in use" comes with an explanation.
func RoutesUsingInstance(ctx context.Context, q Querier, instance string) ([]string, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT route_name FROM route_instances WHERE instance_name = ? ORDER BY route_name`, instance)
	if err != nil {
		return nil, fmt.Errorf("routes using instance %q: %w", instance, err)
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan route using instance %q: %w", instance, err)
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// DeleteInstance removes an instance, refusing when a route still references it.
func DeleteInstance(ctx context.Context, q Querier, name string) error {
	users, err := RoutesUsingInstance(ctx, q, name)
	if err != nil {
		return err
	}
	if len(users) > 0 {
		return &InUseError{Instance: name, Routes: users}
	}

	res, err := q.ExecContext(ctx, `DELETE FROM instances WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete instance %q: %w", name, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete instance %q: %w", name, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpsertRoute creates or replaces a route, including its hosts and targets.
func UpsertRoute(ctx context.Context, q Querier, rec RouteRecord) error {
	// Validated before anything is written, not merely inside the transaction. A
	// caller that passes its own connection rather than a transaction would otherwise
	// be left with a route row whose rules were refused — a half-written route that
	// then points at no instance.
	//
	// It is checked here as well as when the table is built, so an unparseable rule
	// is refused at the point it is written rather than becoming a configuration
	// error that stops the next reload.
	if err := access.ValidateRules(rec.Access); err != nil {
		return &InvalidRuleError{Route: rec.Name, Err: err}
	}

	now := time.Now().Unix()
	if _, err := q.ExecContext(ctx, `
		INSERT INTO routes (name, lb, created_at, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET lb = excluded.lb, updated_at = excluded.updated_at`,
		rec.Name, rec.LB, now, now); err != nil {
		return fmt.Errorf("upsert route %q: %w", rec.Name, err)
	}

	// Replace rather than merge: the caller supplies the complete rule, and a
	// removed hostname has to disappear.
	if _, err := q.ExecContext(ctx, `DELETE FROM route_hosts WHERE route_name = ?`, rec.Name); err != nil {
		return fmt.Errorf("clear hosts for route %q: %w", rec.Name, err)
	}
	position := 0
	for _, host := range rec.Hosts {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO route_hosts (route_name, kind, host, position) VALUES (?, 'exact', ?, ?)`,
			rec.Name, host, position); err != nil {
			return fmt.Errorf("insert host %q for route %q: %w", host, rec.Name, err)
		}
		position++
	}
	for _, pattern := range rec.Wildcards {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO route_hosts (route_name, kind, host, position) VALUES (?, 'wildcard', ?, ?)`,
			rec.Name, pattern, position); err != nil {
			return fmt.Errorf("insert wildcard %q for route %q: %w", pattern, rec.Name, err)
		}
		position++
	}

	if missing, err := missingInstances(ctx, q, rec.Instances); err != nil {
		return err
	} else if len(missing) > 0 {
		return &UnknownInstanceError{Route: rec.Name, Missing: missing}
	}

	// Replace rather than merge, as with the hosts: the caller supplies the complete
	// rule, and a removed entry has to disappear.
	if _, err := q.ExecContext(ctx, `DELETE FROM route_rules WHERE route_name = ?`, rec.Name); err != nil {
		return fmt.Errorf("clear rules for route %q: %w", rec.Name, err)
	}
	for _, group := range []struct {
		kind   string
		values []string
	}{
		{"allow_ip", rec.Access.AllowIPs},
		{"deny_ip", rec.Access.DenyIPs},
		{"allow_name", rec.Access.AllowNames},
		{"deny_name", rec.Access.DenyNames},
	} {
		position := 0
		for _, value := range group.values {
			trimmed := strings.TrimSpace(value)
			if trimmed == "" {
				continue
			}
			if _, err := q.ExecContext(ctx,
				`INSERT INTO route_rules (route_name, kind, value, position) VALUES (?, ?, ?, ?)
				 ON CONFLICT(route_name, kind, value) DO UPDATE SET position = excluded.position`,
				rec.Name, group.kind, trimmed, position); err != nil {
				return fmt.Errorf("insert %s rule %q for route %q: %w", group.kind, trimmed, rec.Name, err)
			}
			position++
		}
	}

	if _, err := q.ExecContext(ctx, `DELETE FROM route_instances WHERE route_name = ?`, rec.Name); err != nil {
		return fmt.Errorf("clear instances for route %q: %w", rec.Name, err)
	}
	for i, name := range rec.Instances {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO route_instances (route_name, instance_name, position) VALUES (?, ?, ?)`,
			rec.Name, name, i); err != nil {
			// The foreign key turns "route points at a missing instance" into a
			// database error, which is the point of having it.
			return fmt.Errorf("route %q references instance %q: %w", rec.Name, name, err)
		}
	}
	return nil
}

// missingInstances reports which of the given names do not exist.
func missingInstances(ctx context.Context, q Querier, names []string) ([]string, error) {
	missing := []string{}
	for _, name := range names {
		var one int
		err := q.QueryRowContext(ctx, `SELECT 1 FROM instances WHERE name = ?`, name).Scan(&one)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			missing = append(missing, name)
		case err != nil:
			return nil, fmt.Errorf("check instance %q: %w", name, err)
		}
	}
	return missing, nil
}

// DeleteRoute removes a route. Its hosts and target rows go with it.
func DeleteRoute(ctx context.Context, q Querier, name string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM routes WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete route %q: %w", name, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete route %q: %w", name, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
