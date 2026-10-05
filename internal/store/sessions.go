package store

import (
	"context"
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
	row := s.db.QueryRowContext(ctx,
		`SELECT u.id, u.username, u.password_hash, u.created_at, u.updated_at
		   FROM auth_sessions s
		   JOIN users u ON u.id = s.user_id
		  WHERE s.token_hash = ? AND s.expires_at > ?`,
		tokenHash, now.Unix())
	u, err := scanUser(row)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return User{}, ErrNotFound
		}
		return User{}, fmt.Errorf("resolve auth session: %w", err)
	}
	return u, nil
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
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM auth_sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("revoke sessions for user %d: %w", userID, err)
	}
	return nil
}
