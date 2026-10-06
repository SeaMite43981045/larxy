package store

// migration0001PanelAccounts creates the panel account tables.
var migration0001PanelAccounts = migration{
	name: "0001_panel_accounts",
	stmts: []string{
		// Panel administrator accounts. The panel is single-admin today, but the
		// table is a real table so that RBAC can be added later without a data
		// migration.
		`CREATE TABLE users (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			username      TEXT    NOT NULL UNIQUE,
			password_hash TEXT    NOT NULL,
			created_at    INTEGER NOT NULL,
			updated_at    INTEGER NOT NULL
		)`,

		// Panel login sessions. Only the SHA-256 of the cookie value is stored, so
		// a database leak does not hand over live sessions.
		`CREATE TABLE auth_sessions (
			token_hash   TEXT    PRIMARY KEY,
			user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			created_at   INTEGER NOT NULL,
			expires_at   INTEGER NOT NULL,
			last_seen_at INTEGER NOT NULL
		)`,
		`CREATE INDEX idx_auth_sessions_expires_at ON auth_sessions(expires_at)`,

		// Free-form key/value settings for the panel.
		`CREATE TABLE settings (
			key        TEXT PRIMARY KEY,
			value      TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
	},
}
