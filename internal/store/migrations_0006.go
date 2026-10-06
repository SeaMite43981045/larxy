package store

// migration0006RouteRules adds each route's own access rules.
//
// A row per rule rather than a JSON column, following route_hosts: the ordering is
// explicit and a duplicate is rejected by the primary key rather than by application
// code. ON DELETE CASCADE because a rule without its route means nothing.
//
// kind is one of allow_ip, deny_ip, allow_name, deny_name. It is a string rather than
// two nullable columns so that adding a kind later is a value change rather than a
// schema change.
var migration0006RouteRules = migration{
	name: "0006_route_rules",
	stmts: []string{
		`CREATE TABLE route_rules (
			route_name TEXT    NOT NULL REFERENCES routes(name) ON DELETE CASCADE,
			kind       TEXT    NOT NULL,
			value      TEXT    NOT NULL,
			position   INTEGER NOT NULL,
			PRIMARY KEY (route_name, kind, value)
		)`,
	},
}
