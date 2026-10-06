package store

// migration0007DropSettings removes a table nothing ever wrote to.
//
// It was created in 0001 as a key/value store for panel settings and never used:
// no statement in the codebase reads or writes it, and the live database has zero
// rows in it. A table that exists but is not part of the model is worse than no
// table, because it reads as a feature that was designed and then half-forgotten.
//
// A future settings store should design its own schema and its own migration. The
// data that would have gone here — the connection policy, retention, timeouts — is
// configuration rather than state, and lives in the configuration file, where it can
// be reviewed and version-controlled.
var migration0007DropSettings = migration{
	name: "0007_drop_unused_settings",
	stmts: []string{
		`DROP TABLE IF EXISTS settings`,
	},
}
