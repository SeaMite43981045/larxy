package store

// migration0002InstancesAndRoutes creates the configuration tables.
//
// Hosts are rows rather than a JSON blob so the ordering is explicit and a
// duplicate is rejected by the primary key rather than by application code.
// route_instances carries ON DELETE RESTRICT because deleting an instance a
// route still points at must fail loudly: the service checks first so it can
// explain which routes are in the way, and this is the backstop that keeps the
// invariant true even if a future caller forgets to.
var migration0002InstancesAndRoutes = migration{
	name: "0002_instances_and_routes",
	stmts: []string{
		`CREATE TABLE instances (
			name             TEXT PRIMARY KEY,
			address          TEXT    NOT NULL,
			enabled          INTEGER NOT NULL DEFAULT 1,
			weight           INTEGER NOT NULL DEFAULT 1,
			forwarding       TEXT    NOT NULL DEFAULT 'none',
			maintenance      INTEGER NOT NULL DEFAULT 0,
			maintenance_motd TEXT    NOT NULL DEFAULT '',
			motd_override    TEXT    NOT NULL DEFAULT '',
			created_at       INTEGER NOT NULL,
			updated_at       INTEGER NOT NULL
		)`,

		`CREATE TABLE routes (
			name       TEXT PRIMARY KEY,
			lb         TEXT    NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,

		// kind is "exact" or "wildcard", kept apart so a pattern can never be
		// mistaken for a literal hostname.
		`CREATE TABLE route_hosts (
			route_name TEXT    NOT NULL REFERENCES routes(name) ON DELETE CASCADE,
			kind       TEXT    NOT NULL,
			host       TEXT    NOT NULL,
			position   INTEGER NOT NULL,
			PRIMARY KEY (route_name, kind, host)
		)`,

		`CREATE TABLE route_instances (
			route_name    TEXT    NOT NULL REFERENCES routes(name) ON DELETE CASCADE,
			instance_name TEXT    NOT NULL REFERENCES instances(name) ON DELETE RESTRICT,
			position      INTEGER NOT NULL,
			PRIMARY KEY (route_name, instance_name)
		)`,
		`CREATE INDEX idx_route_instances_instance ON route_instances(instance_name)`,
	},
}
