package store

import (
	"context"
	"fmt"
	"time"
)

// migration is one schema change. Each is applied exactly once and recorded in
// schema_migrations.
//
// Migrations live one per file so that adding one never means editing Go string
// literals inside another migration's SQL. Never edit an applied migration:
// append a new one.
type migration struct {
	name  string
	stmts []string
}

// migrations are applied in order.
var migrations = []migration{
	migration0001PanelAccounts,
	migration0002InstancesAndRoutes,
	migration0003RBAC,
	migration0004SessionLogs,
	migration0005MetricSamples,
	migration0006RouteRules,
	migration0007DropSettings,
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
