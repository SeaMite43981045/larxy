package store

import (
	"context"
	"fmt"
	"time"
)

// migrations are applied in order, each exactly once, recorded in
// schema_migrations. Never edit an applied migration: append a new one.
var migrations = []struct {
	name  string
	stmts []string
}{
	{
		name: "0001_panel_accounts",
		stmts: []string{
			// Panel administrator accounts. The panel is single-admin today, but
			// the table is a real table so that RBAC can be added later without a
			// data migration.
			`CREATE TABLE users (
				id            INTEGER PRIMARY KEY AUTOINCREMENT,
				username      TEXT    NOT NULL UNIQUE,
				password_hash TEXT    NOT NULL,
				created_at    INTEGER NOT NULL,
				updated_at    INTEGER NOT NULL
			)`,

			// Panel login sessions. Only the SHA-256 of the cookie value is
			// stored, so a database leak does not hand over live sessions.
			`CREATE TABLE auth_sessions (
				token_hash TEXT    PRIMARY KEY,
				user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				created_at INTEGER NOT NULL,
				expires_at INTEGER NOT NULL,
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
	},
}

// migrate applies every migration that has not been applied yet. Each migration
// runs in its own transaction together with its bookkeeping row, so a failure
// leaves the database at a consistent version.
func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    TEXT PRIMARY KEY,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	for _, m := range migrations {
		var exists int
		err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, m.name).Scan(&exists)
		if err != nil {
			return fmt.Errorf("check migration %s: %w", m.name, err)
		}
		if exists > 0 {
			continue
		}

		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", m.name, err)
		}
		for i, stmt := range m.stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				tx.Rollback()
				return fmt.Errorf("migration %s statement %d: %w", m.name, i+1, err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			m.name, time.Now().Unix()); err != nil {
			tx.Rollback()
			return fmt.Errorf("record migration %s: %w", m.name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %s: %w", m.name, err)
		}
	}
	return nil
}
