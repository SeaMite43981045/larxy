package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/SeaMite43981045/larxy/internal/rbac"
)

// ErrBuiltinRole is returned when an operation would remove a role the panel
// relies on.
var ErrBuiltinRole = errors.New("built-in role")

// RoleInUseError reports that a role cannot be deleted because accounts hold it.
type RoleInUseError struct {
	Role  string
	Users []string
}

func (e *RoleInUseError) Error() string {
	return fmt.Sprintf("role %q is held by %d account(s)", e.Role, len(e.Users))
}

// LoadRole reads one role with its permissions and its instance scope.
//
// all_permissions and all_instances short-circuit the two child queries: an
// admin role stores no permission rows by design, so an empty list there means
// "everything" only because the flag says so. Reading the rows anyway and
// treating empty as everything would be a very quiet way to grant total control.
func LoadRole(ctx context.Context, q Querier, name string) (rbac.Role, error) {
	var (
		role                            rbac.Role
		builtin, allPerms, allInstances int
	)
	err := q.QueryRowContext(ctx,
		`SELECT name, builtin, all_permissions, all_instances FROM roles WHERE name = ?`, name).
		Scan(&role.Name, &builtin, &allPerms, &allInstances)
	if errors.Is(err, sql.ErrNoRows) {
		return rbac.Role{}, ErrNotFound
	}
	if err != nil {
		return rbac.Role{}, fmt.Errorf("load role %q: %w", name, err)
	}

	role.Builtin = builtin != 0
	role.AllPermissions = allPerms != 0
	role.AllInstances = allInstances != 0

	if !role.AllPermissions {
		perms, err := rolePermissions(ctx, q, name)
		if err != nil {
			return rbac.Role{}, err
		}
		role.Permissions = perms
	}
	if !role.AllInstances {
		instances, err := roleInstances(ctx, q, name)
		if err != nil {
			return rbac.Role{}, err
		}
		role.Instances = instances
	}
	return role, nil
}

func rolePermissions(ctx context.Context, q Querier, name string) ([]rbac.Permission, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT permission FROM role_permissions WHERE role_name = ? ORDER BY permission`, name)
	if err != nil {
		return nil, fmt.Errorf("load permissions for role %q: %w", name, err)
	}
	defer rows.Close()

	out := []rbac.Permission{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("scan permission for role %q: %w", name, err)
		}
		out = append(out, rbac.Permission(p))
	}
	return out, rows.Err()
}

func roleInstances(ctx context.Context, q Querier, name string) ([]string, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT instance_name FROM role_instances WHERE role_name = ? ORDER BY instance_name`, name)
	if err != nil {
		return nil, fmt.Errorf("load scope for role %q: %w", name, err)
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var instance string
		if err := rows.Scan(&instance); err != nil {
			return nil, fmt.Errorf("scan scope for role %q: %w", name, err)
		}
		out = append(out, instance)
	}
	return out, rows.Err()
}

// ListRoles returns every role, by name.
//
// The role rows are read into memory before their children are fetched: the pool
// holds a single connection, so a nested query while the outer cursor is open
// would wait for the connection that cursor is holding.
func ListRoles(ctx context.Context, q Querier) ([]rbac.Role, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM roles ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan role name: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("list roles: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}

	out := make([]rbac.Role, 0, len(names))
	for _, name := range names {
		role, err := LoadRole(ctx, q, name)
		if err != nil {
			return nil, err
		}
		out = append(out, role)
	}
	return out, nil
}

// UpsertRole creates or replaces a role.
//
// Permissions are validated against the vocabulary here rather than trusted: a
// stored typo would otherwise grant nothing at all, and the symptom — a role that
// appears to have a permission but does not work — is hard to trace back.
func UpsertRole(ctx context.Context, q Querier, role rbac.Role) error {
	for _, p := range role.Permissions {
		if !rbac.Valid(p) {
			return fmt.Errorf("role %q: %q is not a permission this build knows", role.Name, p)
		}
	}

	now := time.Now().Unix()
	if _, err := q.ExecContext(ctx, `
		INSERT INTO roles (name, builtin, all_permissions, all_instances, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			all_permissions = excluded.all_permissions,
			all_instances   = excluded.all_instances,
			updated_at      = excluded.updated_at`,
		role.Name, boolToInt(role.Builtin), boolToInt(role.AllPermissions),
		boolToInt(role.AllInstances), now, now); err != nil {
		return fmt.Errorf("upsert role %q: %w", role.Name, err)
	}

	// Replace rather than merge: removing a permission has to remove it.
	if _, err := q.ExecContext(ctx,
		`DELETE FROM role_permissions WHERE role_name = ?`, role.Name); err != nil {
		return fmt.Errorf("clear permissions for role %q: %w", role.Name, err)
	}
	if !role.AllPermissions {
		for _, p := range role.Permissions {
			if _, err := q.ExecContext(ctx,
				`INSERT INTO role_permissions (role_name, permission) VALUES (?, ?)`,
				role.Name, string(p)); err != nil {
				return fmt.Errorf("insert permission %q for role %q: %w", p, role.Name, err)
			}
		}
	}

	if _, err := q.ExecContext(ctx,
		`DELETE FROM role_instances WHERE role_name = ?`, role.Name); err != nil {
		return fmt.Errorf("clear scope for role %q: %w", role.Name, err)
	}
	if !role.AllInstances {
		for _, instance := range role.Instances {
			if _, err := q.ExecContext(ctx,
				`INSERT INTO role_instances (role_name, instance_name) VALUES (?, ?)`,
				role.Name, instance); err != nil {
				// The foreign key turns "the role names an instance that does not
				// exist" into an error, which is the point of keeping it.
				return fmt.Errorf("role %q scopes a missing instance %q: %w",
					role.Name, instance, err)
			}
		}
	}
	return nil
}

// UsersWithRole names the accounts holding a role.
func UsersWithRole(ctx context.Context, q Querier, name string) ([]string, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT username FROM users WHERE role_name = ? ORDER BY username`, name)
	if err != nil {
		return nil, fmt.Errorf("users with role %q: %w", name, err)
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, fmt.Errorf("scan user with role %q: %w", name, err)
		}
		out = append(out, username)
	}
	return out, rows.Err()
}

// DeleteRole removes a role, refusing built-in ones and any role still held.
func DeleteRole(ctx context.Context, q Querier, name string) error {
	role, err := LoadRole(ctx, q, name)
	if err != nil {
		return err
	}
	if role.Builtin {
		return fmt.Errorf("role %q: %w", name, ErrBuiltinRole)
	}

	holders, err := UsersWithRole(ctx, q, name)
	if err != nil {
		return err
	}
	if len(holders) > 0 {
		return &RoleInUseError{Role: name, Users: holders}
	}

	res, err := q.ExecContext(ctx, `DELETE FROM roles WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete role %q: %w", name, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete role %q: %w", name, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// LoadPrincipal assembles who a user is and what they may do.
//
// This runs on every authenticated request rather than being cached in the
// session, so that changing a role or disabling an account takes effect on the
// other user's next request instead of whenever they next sign in.
func LoadPrincipal(ctx context.Context, q Querier, userID int64) (*rbac.Principal, error) {
	var (
		username string
		roleName string
		disabled int
	)
	err := q.QueryRowContext(ctx,
		`SELECT username, role_name, disabled FROM users WHERE id = ?`, userID).
		Scan(&username, &roleName, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load principal for user %d: %w", userID, err)
	}
	if disabled != 0 {
		// A disabled account must not resolve to a principal at all, so that
		// every caller treats it as unauthenticated rather than having to
		// remember to check a flag.
		return nil, ErrNotFound
	}

	role, err := LoadRole(ctx, q, roleName)
	if err != nil {
		return nil, fmt.Errorf("load role %q for user %q: %w", roleName, username, err)
	}
	return rbac.NewPrincipal(userID, username, role), nil
}

// presetRoles are the roles every installation starts with.
//
// admin holds everything implicitly. operator and viewer hold explicit lists, so
// a capability added in a later release is not handed to them silently.
func PresetRoles() []rbac.Role {
	return []rbac.Role{
		{
			Name:           "admin",
			Builtin:        true,
			AllPermissions: true,
			AllInstances:   true,
		},
		{
			Name:         "operator",
			Builtin:      true,
			AllInstances: true,
			Permissions: []rbac.Permission{
				rbac.DashboardView,
				rbac.InstancesView,
				rbac.InstancesWrite,
				rbac.RoutesView,
				rbac.RoutesWrite,
				rbac.LogsView,
			},
		},
		{
			Name:         "viewer",
			Builtin:      true,
			AllInstances: true,
			Permissions: []rbac.Permission{
				rbac.DashboardView,
				rbac.InstancesView,
				rbac.RoutesView,
				rbac.LogsView,
			},
		},
	}
}

// SeedPresetRoles creates the built-in roles if there are none, and reports
// whether it did anything.
func SeedPresetRoles(ctx context.Context, q Querier) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(1) FROM roles`).Scan(&n); err != nil {
		return false, fmt.Errorf("count roles: %w", err)
	}
	if n > 0 {
		return false, nil
	}
	for _, role := range PresetRoles() {
		if err := UpsertRole(ctx, q, role); err != nil {
			return false, err
		}
	}
	return true, nil
}
