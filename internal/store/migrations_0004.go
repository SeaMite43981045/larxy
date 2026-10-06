package store

// migration0004SessionLogs adds the connection log.
//
// The log is the only place a finished connection survives: the registry the panel
// reads is in memory and holds only what is happening now, so anything that ended
// while nobody was looking would otherwise be gone.
var migration0004SessionLogs = migration{
	name: "0004_session_logs",
	stmts: []string{
		`CREATE TABLE session_logs (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			started_at  INTEGER NOT NULL,
			ended_at    INTEGER NOT NULL,
			duration_ms INTEGER NOT NULL,
			client_ip   TEXT    NOT NULL,
			host        TEXT    NOT NULL,
			raw_host    TEXT    NOT NULL,
			protocol    INTEGER NOT NULL,
			intent      INTEGER NOT NULL,
			route       TEXT    NOT NULL,
			instance    TEXT    NOT NULL,
			backend     TEXT    NOT NULL,
			player      TEXT    NOT NULL,
			bytes_up    INTEGER NOT NULL,
			bytes_down  INTEGER NOT NULL,
			result      TEXT    NOT NULL,
			error       TEXT    NOT NULL
		)`,
		// The panel reads newest first and prunes by age, so ended_at carries both.
		`CREATE INDEX idx_session_logs_ended_at ON session_logs(ended_at DESC)`,
		// Filtering by player is the query an operator actually makes: "when was
		// this name last here, and from where".
		`CREATE INDEX idx_session_logs_player ON session_logs(player)`,
	},
}
