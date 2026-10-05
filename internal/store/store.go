// Package store owns the SQLite database: opening it with the pragmas larxy
// depends on, applying migrations, and the repositories for panel state.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" driver
)

// ErrNotFound is returned by repository lookups that match no row.
var ErrNotFound = errors.New("not found")

// Store wraps the database handle.
//
// SQLite allows a single writer, so the pool is capped at one connection and
// all writes are serialised by the driver rather than fighting over locks.
// Reads are equally affected, which is acceptable because the panel is a
// low-traffic control plane: the Minecraft data plane never touches SQLite on
// the hot path.
type Store struct {
	db   *sql.DB
	path string
}

// Open creates (if needed) and opens the database, then brings the schema up to
// date.
func Open(ctx context.Context, path string) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path %q: %w", path, err)
	}
	if dir := filepath.Dir(abs); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create database directory %s: %w", dir, err)
		}
	}

	db, err := sql.Open("sqlite", dsn(abs))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect to database %s: %w", abs, err)
	}

	s := &Store{db: db, path: abs}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// dsn builds a SQLite URI with the pragmas larxy relies on:
//
//   - WAL: readers never block the writer, and a crash cannot corrupt the file.
//   - busy_timeout: wait instead of failing instantly when a lock is held.
//   - synchronous=NORMAL: the durability/throughput trade-off WAL is designed for.
//   - foreign_keys: off by default in SQLite; we want the constraints enforced.
func dsn(abs string) string {
	const params = "_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=foreign_keys(ON)"
	return "file:" + escapeURIPath(abs) + "?" + params
}

// escapeURIPath percent-encodes the characters that would otherwise terminate
// or alter a SQLite URI filename. Windows paths are converted to forward
// slashes first, which SQLite accepts.
func escapeURIPath(p string) string {
	p = filepath.ToSlash(p)
	// A single pass, so an escaped '%' is never escaped twice.
	return strings.NewReplacer(
		"%", "%25",
		" ", "%20",
		"?", "%3F",
		"#", "%23",
	).Replace(p)
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// Path returns the absolute database path.
func (s *Store) Path() string { return s.path }

// DB exposes the handle for tests and future repositories.
func (s *Store) DB() *sql.DB { return s.db }
