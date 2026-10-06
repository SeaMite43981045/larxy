package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/SeaMite43981045/larxy/internal/rbac"
)

func newStore(t *testing.T) *Store {
	t.Helper()

	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestSeedPresetRoles(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	seeded, err := SeedPresetRoles(ctx, st.DB())
	if err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	if !seeded {
		t.Fatal("an empty database should have been seeded")
	}

	// Idempotent: a second call must not duplicate or reset anything.
	again, err := SeedPresetRoles(ctx, st.DB())
	if err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if again {
		t.Error("roles were seeded twice")
	}

	roles, err := ListRoles(ctx, st.DB())
	if err != nil {
		t.Fatalf("list roles: %v", err)
	}
	if len(roles) != 3 {
		t.Fatalf("got %d roles, want 3", len(roles))
	}

	admin, err := LoadRole(ctx, st.DB(), "admin")
	if err != nil {
		t.Fatalf("load admin: %v", err)
	}
	if !admin.AllPermissions || !admin.AllInstances || !admin.Builtin {
		t.Errorf("admin role = %+v", admin)
	}
	// The whole point of the flag: admin stores no permission rows.
	if len(admin.Permissions) != 0 {
		t.Errorf("admin stores %d permission rows, want 0", len(admin.Permissions))
	}
	if len(admin.EffectivePermissions()) != len(rbac.AllPermissions()) {
		t.Error("admin does not hold every permission")
	}

	// operator and viewer keep explicit lists, so a capability added later is not
	// silently granted to them.
	operator, err := LoadRole(ctx, st.DB(), "operator")
	if err != nil {
		t.Fatalf("load operator: %v", err)
	}
	if operator.AllPermissions {
		t.Error("operator should not hold implicit permissions")
	}
	if len(operator.Permissions) == 0 {
		t.Error("operator has no stored permissions")
	}
	if slices.Contains(operator.EffectivePermissions(), rbac.UsersWrite) {
		t.Error("operator can manage users")
	}
}

func TestUpsertRoleRoundTrips(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	// The scope references instances, and the foreign key means they have to
	// exist first.
	for _, name := range []string{"paper", "lobby"} {
		if err := UpsertInstance(ctx, st.DB(), InstanceRecord{
			Name: name, Address: "127.0.0.1:25566", Enabled: true, Weight: 1, Forwarding: "none",
		}); err != nil {
			t.Fatalf("create instance %q: %v", name, err)
		}
	}

	role := rbac.Role{
		Name:         "moderator",
		AllInstances: false,
		Instances:    []string{"paper", "lobby"},
		Permissions:  []rbac.Permission{rbac.InstancesView, rbac.RoutesView},
	}
	if err := UpsertRole(ctx, st.DB(), role); err != nil {
		t.Fatalf("upsert role: %v", err)
	}
	got, err := LoadRole(ctx, st.DB(), "moderator")
	if err != nil {
		t.Fatalf("load role: %v", err)
	}
	if got.AllInstances {
		t.Error("scope should be restricted")
	}
	if len(got.Instances) != 2 {
		t.Errorf("scope = %v, want two instances", got.Instances)
	}
	if len(got.Permissions) != 2 {
		t.Errorf("permissions = %v", got.Permissions)
	}
}

func TestUpsertRoleRejectsUnknownPermission(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	// A stored typo would grant nothing at all, and the symptom — a permission
	// that appears to be set but does not work — is hard to trace back.
	err := UpsertRole(ctx, st.DB(), rbac.Role{
		Name: "typo", AllInstances: true, Permissions: []rbac.Permission{"instances.destroy"},
	})
	if err == nil {
		t.Fatal("an invented permission was stored")
	}
}

func TestUpsertRoleRejectsMissingInstanceInScope(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	err := UpsertRole(ctx, st.DB(), rbac.Role{
		Name: "ghost", AllInstances: false, Instances: []string{"not-a-real-instance"},
		Permissions: []rbac.Permission{rbac.InstancesView},
	})
	if err == nil {
		t.Fatal("a scope naming a missing instance was stored")
	}
}

func TestReplacingAPermissionSetRemovesTheOldOne(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	if err := UpsertRole(ctx, st.DB(), rbac.Role{
		Name: "shrinking", AllInstances: true,
		Permissions: []rbac.Permission{rbac.InstancesView, rbac.InstancesWrite},
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := UpsertRole(ctx, st.DB(), rbac.Role{
		Name: "shrinking", AllInstances: true,
		Permissions: []rbac.Permission{rbac.InstancesView},
	}); err != nil {
		t.Fatalf("upsert again: %v", err)
	}

	got, err := LoadRole(ctx, st.DB(), "shrinking")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got.Permissions) != 1 || got.Permissions[0] != rbac.InstancesView {
		t.Errorf("permissions = %v, want just instances.view", got.Permissions)
	}
}

func TestDeleteRoleRefusesBuiltinAndInUse(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	if _, err := SeedPresetRoles(ctx, st.DB()); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Built-in is reported first, and that is the more accurate reason: a
	// built-in role can never be deleted regardless of who holds it.
	if err := DeleteRole(ctx, st.DB(), "admin"); !errors.Is(err, ErrBuiltinRole) {
		t.Errorf("deleting a built-in role: %v, want ErrBuiltinRole", err)
	}
	if err := DeleteRole(ctx, st.DB(), "operator"); !errors.Is(err, ErrBuiltinRole) {
		t.Errorf("deleting a built-in role: %v, want ErrBuiltinRole", err)
	}

	// A non-built-in role that someone holds cannot be deleted either, or that
	// account would be left with a dangling role reference and no authority.
	if err := UpsertRole(ctx, st.DB(), rbac.Role{
		Name: "custom", AllInstances: true, Permissions: []rbac.Permission{rbac.InstancesView},
	}); err != nil {
		t.Fatalf("upsert custom: %v", err)
	}
	if _, err := CreateUser(ctx, st.DB(), "alice", "hash", "custom"); err != nil {
		t.Fatalf("create user: %v", err)
	}

	err := DeleteRole(ctx, st.DB(), "custom")
	var inUse *RoleInUseError
	if !errors.As(err, &inUse) {
		t.Fatalf("deleting a role in use: %v, want *RoleInUseError", err)
	}
	if len(inUse.Users) != 1 || inUse.Users[0] != "alice" {
		t.Errorf("holders = %v", inUse.Users)
	}

	// An unused non-built-in role can go.
	if err := UpsertRole(ctx, st.DB(), rbac.Role{Name: "spare", AllInstances: true}); err != nil {
		t.Fatalf("upsert spare: %v", err)
	}
	if err := DeleteRole(ctx, st.DB(), "spare"); err != nil {
		t.Fatalf("delete unused role: %v", err)
	}
	if _, err := LoadRole(ctx, st.DB(), "spare"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the role survived deletion: %v", err)
	}
}

func TestLoadPrincipalFollowsRoleChangesImmediately(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	if _, err := SeedPresetRoles(ctx, st.DB()); err != nil {
		t.Fatalf("seed: %v", err)
	}

	user, err := CreateUser(ctx, st.DB(), "bob", "hash", "viewer")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	p, err := LoadPrincipal(ctx, st.DB(), user.ID)
	if err != nil {
		t.Fatalf("load principal: %v", err)
	}
	if p.Has(rbac.InstancesWrite) {
		t.Error("a viewer can write instances")
	}
	if !p.Has(rbac.InstancesView) {
		t.Error("a viewer cannot see instances")
	}

	// Promoting takes effect on the next load, with no re-login, because the
	// principal is resolved per request rather than cached in the session.
	if err := SetUserRole(ctx, st.DB(), user.ID, "operator"); err != nil {
		t.Fatalf("promote: %v", err)
	}
	p, err = LoadPrincipal(ctx, st.DB(), user.ID)
	if err != nil {
		t.Fatalf("load principal after promotion: %v", err)
	}
	if !p.Has(rbac.InstancesWrite) {
		t.Error("the promotion did not take effect")
	}
}

func TestDisabledUserHasNoPrincipal(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	if _, err := SeedPresetRoles(ctx, st.DB()); err != nil {
		t.Fatalf("seed: %v", err)
	}

	user, err := CreateUser(ctx, st.DB(), "carol", "hash", "operator")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := SetUserDisabled(ctx, st.DB(), user.ID, true); err != nil {
		t.Fatalf("disable: %v", err)
	}

	// A disabled account must not resolve to a principal, so every caller treats
	// it as unauthenticated instead of having to remember to check a flag.
	if _, err := LoadPrincipal(ctx, st.DB(), user.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("disabled user resolved to a principal: %v", err)
	}
}

func TestCountEnabledFullAdmins(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	if _, err := SeedPresetRoles(ctx, st.DB()); err != nil {
		t.Fatalf("seed: %v", err)
	}

	n, err := CountEnabledFullAdmins(ctx, st.DB())
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Errorf("count = %d, want 0 before any account exists", n)
	}

	admin, err := CreateUser(ctx, st.DB(), "root", "hash", "admin")
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	if _, err := CreateUser(ctx, st.DB(), "op", "hash", "operator"); err != nil {
		t.Fatalf("create operator: %v", err)
	}

	if n, _ = CountEnabledFullAdmins(ctx, st.DB()); n != 1 {
		t.Errorf("count = %d, want 1", n)
	}

	// Disabling the last one would lock everybody out, which is exactly what the
	// count exists to detect.
	if err := SetUserDisabled(ctx, st.DB(), admin.ID, true); err != nil {
		t.Fatalf("disable admin: %v", err)
	}
	if n, _ = CountEnabledFullAdmins(ctx, st.DB()); n != 0 {
		t.Errorf("count = %d, want 0 once the only administrator is disabled", n)
	}
}

func TestUserRoundTripCarriesRoleAndDisabled(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	if _, err := SeedPresetRoles(ctx, st.DB()); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if _, err := CreateUser(ctx, st.DB(), "dave", "hash", "viewer"); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := st.UserByUsername(ctx, "dave")
	if err != nil {
		t.Fatalf("look up: %v", err)
	}
	if got.RoleName != "viewer" {
		t.Errorf("role = %q, want viewer", got.RoleName)
	}
	if got.Disabled {
		t.Error("a new account should be enabled")
	}

	if err := SetUserPassword(ctx, st.DB(), got.ID, "newhash"); err != nil {
		t.Fatalf("set password: %v", err)
	}
	after, err := st.UserByID(ctx, got.ID)
	if err != nil {
		t.Fatalf("look up after: %v", err)
	}
	if after.PasswordHash != "newhash" {
		t.Error("the password hash was not updated")
	}

	users, err := ListUsers(ctx, st.DB())
	if err != nil {
		t.Fatalf("list users: %v", err)
	}
	if len(users) != 1 {
		t.Errorf("got %d users, want 1", len(users))
	}
}
