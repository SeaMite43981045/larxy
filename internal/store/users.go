package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// User is a panel account.
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	// RoleName references roles(name). The reference is enforced here rather than
	// by a foreign key because SQLite cannot add one through ALTER TABLE; see
	// migration0003.
	RoleName string
	// Disabled accounts keep their row but cannot sign in, and their existing
	// sessions stop resolving.
	Disabled  bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

const userColumns = `id, username, password_hash, role_name, disabled, created_at, updated_at`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var (
		u                    User
		disabled             int
		createdAt, updatedAt int64
	)
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.RoleName, &disabled,
		&createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}
	u.Disabled = disabled != 0
	u.CreatedAt = time.Unix(createdAt, 0)
	u.UpdatedAt = time.Unix(updatedAt, 0)
	return u, nil
}

// CountUsers reports how many panel accounts exist, which drives first-run
// bootstrap.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	return CountUsersQ(ctx, s.db)
}

// CountUsersQ counts accounts on any querier.
func CountUsersQ(ctx context.Context, q Querier) (int, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(1) FROM users`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return n, nil
}

// ListUsers returns every account, by name.
func ListUsers(ctx context.Context, q Querier) ([]User, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+userColumns+` FROM users ORDER BY username`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CreateUser inserts a panel account with a role.
func CreateUser(ctx context.Context, q Querier, username, passwordHash, roleName string) (User, error) {
	now := time.Now().Unix()
	res, err := q.ExecContext(ctx,
		`INSERT INTO users (username, password_hash, role_name, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?)`,
		username, passwordHash, roleName, now, now)
	if err != nil {
		return User{}, fmt.Errorf("create user %q: %w", username, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return User{}, fmt.Errorf("create user %q: read id: %w", username, err)
	}
	return User{
		ID:           id,
		Username:     username,
		PasswordHash: passwordHash,
		RoleName:     roleName,
		CreatedAt:    time.Unix(now, 0),
		UpdatedAt:    time.Unix(now, 0),
	}, nil
}

// LoadUserByUsername looks up an account by name, returning ErrNotFound if absent.
func LoadUserByUsername(ctx context.Context, q Querier, username string) (User, error) {
	row := q.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE username = ?`, username)
	u, err := scanUser(row)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return User{}, fmt.Errorf("look up user %q: %w", username, err)
	}
	return u, err
}

// LoadUserByID looks up an account by primary key.
func LoadUserByID(ctx context.Context, q Querier, id int64) (User, error) {
	row := q.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE id = ?`, id)
	u, err := scanUser(row)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return User{}, fmt.Errorf("look up user %d: %w", id, err)
	}
	return u, err
}

// UserByUsername looks up an account by name on the pool.
func (s *Store) UserByUsername(ctx context.Context, username string) (User, error) {
	return LoadUserByUsername(ctx, s.db, username)
}

// UserByID looks up an account by primary key on the pool.
func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return LoadUserByID(ctx, s.db, id)
}

// SetUserPassword replaces an account's password hash.
func SetUserPassword(ctx context.Context, q Querier, id int64, passwordHash string) error {
	res, err := q.ExecContext(ctx,
		`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		passwordHash, time.Now().Unix(), id)
	if err != nil {
		return fmt.Errorf("update password for user %d: %w", id, err)
	}
	return rowsAffected(res, "user", id)
}

// SetUserRole moves an account to another role.
func SetUserRole(ctx context.Context, q Querier, id int64, roleName string) error {
	res, err := q.ExecContext(ctx,
		`UPDATE users SET role_name = ?, updated_at = ? WHERE id = ?`,
		roleName, time.Now().Unix(), id)
	if err != nil {
		return fmt.Errorf("set role for user %d: %w", id, err)
	}
	return rowsAffected(res, "user", id)
}

// SetUserDisabled enables or disables an account.
func SetUserDisabled(ctx context.Context, q Querier, id int64, disabled bool) error {
	res, err := q.ExecContext(ctx,
		`UPDATE users SET disabled = ?, updated_at = ? WHERE id = ?`,
		boolToInt(disabled), time.Now().Unix(), id)
	if err != nil {
		return fmt.Errorf("set disabled for user %d: %w", id, err)
	}
	return rowsAffected(res, "user", id)
}

// DeleteUser removes an account. Its sessions go with it.
func DeleteUser(ctx context.Context, q Querier, id int64) error {
	res, err := q.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete user %d: %w", id, err)
	}
	return rowsAffected(res, "user", id)
}

// CountEnabledFullAdmins reports how many enabled accounts hold a role flagged
// all_permissions.
//
// This is the anti-lockout invariant: it must never reach zero, or nobody can
// administer the panel again and the only way back is to edit the database by
// hand.
func CountEnabledFullAdmins(ctx context.Context, q Querier) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `
		SELECT COUNT(1)
		  FROM users u
		  JOIN roles r ON r.name = u.role_name
		 WHERE u.disabled = 0 AND r.all_permissions = 1`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count full administrators: %w", err)
	}
	return n, nil
}

func rowsAffected(res sql.Result, kind string, id int64) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update %s %d: %w", kind, id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
