package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// CreateAuthSession records a new panel login session. Only the hash of the
// cookie value is ever persisted.
func (s *Store) CreateAuthSession(ctx context.Context, tokenHash string, userID int64, expiresAt time.Time) error {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO auth_sessions (token_hash, user_id, created_at, expires_at, last_seen_at)
		 VALUES (?, ?, ?, ?, ?)`,
		tokenHash, userID, now, expiresAt.Unix(), now)
	if err != nil {
		return fmt.Errorf("create auth session: %w", err)
	}
	return nil
}

// AuthSessionUser resolves a session token hash to its account, rejecting
// expired sessions. It returns ErrNotFound when the session is unknown or has
// expired.
func (s *Store) AuthSessionUser(ctx context.Context, tokenHash string, now time.Time) (User, error) {
	// Two queries rather than one join. The join would need the user columns
	// spelled out with a table prefix, which is a second copy of the list in
	// userColumns — and a copy that goes stale the moment a column is added,
	// which is exactly what happened when role_name and disabled arrived.
	var userID int64
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id FROM auth_sessions WHERE token_hash = ? AND expires_at > ?`,
		tokenHash, now.Unix()).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("resolve auth session: %w", err)
	}
	return LoadUserByID(ctx, s.db, userID)
}

// TouchAuthSession records session activity. Errors are returned so callers can
// log them, but they are never fatal to a request.
func (s *Store) TouchAuthSession(ctx context.Context, tokenHash string, now time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE auth_sessions SET last_seen_at = ? WHERE token_hash = ?`,
		now.Unix(), tokenHash)
	if err != nil {
		return fmt.Errorf("touch auth session: %w", err)
	}
	return nil
}

// DeleteAuthSession removes a single session, which is what makes logout
// actually revoke access (something a stateless JWT cannot do).
func (s *Store) DeleteAuthSession(ctx context.Context, tokenHash string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM auth_sessions WHERE token_hash = ?`, tokenHash); err != nil {
		return fmt.Errorf("delete auth session: %w", err)
	}
	return nil
}

// DeleteExpiredAuthSessions prunes sessions that are past their expiry.
func (s *Store) DeleteExpiredAuthSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM auth_sessions WHERE expires_at <= ?`, now.Unix())
	if err != nil {
		return 0, fmt.Errorf("prune auth sessions: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune auth sessions: %w", err)
	}
	return n, nil
}

// DeleteUserAuthSessions revokes every session of an account, e.g. after a
// password change.
func (s *Store) DeleteUserAuthSessions(ctx context.Context, userID int64) error {
	return DeleteUserAuthSessionsQ(ctx, s.db, userID)
}

// DeleteUserAuthSessionsQ revokes every session for an account.
//
// It takes a Querier because revoking has to happen in the same transaction as
// the password change it belongs to: a password that is replaced without its
// sessions being revoked leaves the old sessions usable, and doing the two
// separately means a failure between them is possible.
func DeleteUserAuthSessionsQ(ctx context.Context, q Querier, userID int64) error {
	if _, err := q.ExecContext(ctx,
		`DELETE FROM auth_sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("revoke sessions for user %d: %w", userID, err)
	}
	return nil
}
