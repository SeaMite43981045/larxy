package accountsvc

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/SeaMite43981045/larxy/internal/auth"
	"github.com/SeaMite43981045/larxy/internal/rbac"
	"github.com/SeaMite43981045/larxy/internal/store"
)

const testPassword = "correct-horse-battery"

func newService(t *testing.T) (*Service, *store.Store) {
	t.Helper()

	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	if _, err := store.SeedPresetRoles(context.Background(), st.DB()); err != nil {
		t.Fatalf("seed roles: %v", err)
	}
	return New(st, slog.New(slog.NewTextHandler(io.Discard, nil))), st
}

// fullAdmin is the principal the panel's first account has.
func fullAdmin() *rbac.Principal {
	return rbac.NewPrincipal(1, "root", rbac.Role{Name: "admin", AllPermissions: true, AllInstances: true})
}

// limitedAdmin can manage users but holds nothing else, which is the case that
// must not be able to take over the full administrator.
func limitedAdmin() *rbac.Principal {
	return rbac.NewPrincipal(2, "limited", rbac.Role{
		Name:         "useradmin",
		AllInstances: true,
		Permissions:  []rbac.Permission{rbac.UsersView, rbac.UsersWrite, rbac.DashboardView},
	})
}

// operator is the preset role: it can write configuration but not users.
func operator() *rbac.Principal {
	return rbac.NewPrincipal(3, "op", rbac.Role{
		Name:         "operator",
		AllInstances: true,
		Permissions: []rbac.Permission{
			rbac.DashboardView, rbac.InstancesView, rbac.InstancesWrite,
			rbac.RoutesView, rbac.RoutesWrite, rbac.LogsView,
		},
	})
}

// scopedUserAdmin can manage users but only within a named set of instances.
func scopedUserAdmin(instances ...string) *rbac.Principal {
	return rbac.NewPrincipal(4, "scoped-admin", rbac.Role{
		Name:         "scoped-useradmin",
		AllInstances: false,
		Instances:    instances,
		Permissions: []rbac.Permission{
			rbac.UsersView, rbac.UsersWrite, rbac.InstancesView, rbac.DashboardView,
		},
	})
}

func mustCreateUser(t *testing.T, svc *Service, actor *rbac.Principal, username, role string) store.User {
	t.Helper()
	u, err := svc.CreateUser(context.Background(), actor, username, testPassword, role)
	if err != nil {
		t.Fatalf("create user %q: %v", username, err)
	}
	return u
}

func TestCreateUserRefusesEscalation(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()

	// An operator holds no user permissions at all, so it cannot create accounts
	// however harmless the role it names. This is the check that can be forgotten
	// when only the "do not grant more than you hold" rule is implemented: the
	// operator holds everything in the viewer role but has no business managing
	// accounts at all.
	if _, err := svc.CreateUser(ctx, operator(), "newbie", testPassword, "viewer"); !errors.Is(err, ErrForbidden) {
		t.Errorf("an operator created an account: %v, want ErrForbidden", err)
	}

	// A user administrator that is not all-powerful cannot mint a full
	// administrator: that is the escalation this rule exists to stop.
	_, err := svc.CreateUser(ctx, limitedAdmin(), "sneaky", testPassword, "admin")
	if !errors.Is(err, ErrEscalation) {
		t.Errorf("creating a full administrator from a limited one: %v, want ErrEscalation", err)
	}

	// Nor can it hand out a preset role holding permissions it does not have.
	// The viewer role can see instances and routes; this actor cannot, so it may
	// not confer them.
	if _, err := svc.CreateUser(ctx, limitedAdmin(), "viewer1", testPassword, "viewer"); !errors.Is(err, ErrEscalation) {
		t.Errorf("handing out a role with permissions the actor lacks: %v, want ErrEscalation", err)
	}

	// Within its own authority it can create roles and accounts.
	if err := svc.CreateRole(ctx, limitedAdmin(), rbac.Role{
		Name: "assistant", AllInstances: true,
		Permissions: []rbac.Permission{rbac.UsersView},
	}); err != nil {
		t.Fatalf("creating a role within authority: %v", err)
	}
	if _, err := svc.CreateUser(ctx, limitedAdmin(), "helper", testPassword, "assistant"); err != nil {
		t.Errorf("creating an account within authority: %v", err)
	}
}

func TestCreateUserRejectsDuplicateAndWeakPassword(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()

	mustCreateUser(t, svc, fullAdmin(), "alice", "viewer")

	if _, err := svc.CreateUser(ctx, fullAdmin(), "alice", testPassword, "viewer"); !errors.Is(err, ErrUsernameTaken) {
		t.Errorf("duplicate username: %v, want ErrUsernameTaken", err)
	}
	if _, err := svc.CreateUser(ctx, fullAdmin(), "bob", "short", "viewer"); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("short password: %v, want ErrWeakPassword", err)
	}
	if _, err := svc.CreateUser(ctx, fullAdmin(), "carol", "carol", "viewer"); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("password equal to the username: %v, want ErrWeakPassword", err)
	}
	// An unknown role is refused rather than stored as a dangling reference.
	if _, err := svc.CreateUser(ctx, fullAdmin(), "dave", testPassword, "nonexistent"); err == nil {
		t.Error("an account was created with a role that does not exist")
	}
}

func TestCannotChangeOwnRoleOrDisableSelf(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()
	admin := fullAdmin()

	// Changing your own role is the obvious self-escalation route, and disabling
	// yourself is how an accidental lockout starts.
	if err := svc.SetUserRole(ctx, admin, admin.UserID, "viewer"); !errors.Is(err, ErrSelfChange) {
		t.Errorf("changing own role: %v, want ErrSelfChange", err)
	}
	if err := svc.SetUserDisabled(ctx, admin, admin.UserID, true); !errors.Is(err, ErrSelfChange) {
		t.Errorf("disabling self: %v, want ErrSelfChange", err)
	}
	if err := svc.DeleteUser(ctx, admin, admin.UserID); !errors.Is(err, ErrSelfChange) {
		t.Errorf("deleting self: %v, want ErrSelfChange", err)
	}
}

func TestLastAdministratorCannotBeRemoved(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()
	admin := fullAdmin()

	// The account that makes the panel administrable. The actor is a different
	// principal so the self-checks do not fire first.
	root := mustCreateUser(t, svc, admin, "root2", "admin")
	actor := rbac.NewPrincipal(99, "peer", rbac.Role{Name: "admin", AllPermissions: true, AllInstances: true})

	if err := svc.SetUserDisabled(ctx, actor, root.ID, true); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("disabling the only administrator: %v, want ErrLastAdmin", err)
	}
	if err := svc.DeleteUser(ctx, actor, root.ID); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("deleting the only administrator: %v, want ErrLastAdmin", err)
	}
	if err := svc.SetUserRole(ctx, actor, root.ID, "viewer"); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("demoting the only administrator: %v, want ErrLastAdmin", err)
	}

	// The refusals must have left the account untouched, not half-changed.
	after, err := store.LoadUserByID(ctx, svc.store.DB(), root.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if after.Disabled || after.RoleName != "admin" {
		t.Errorf("a refused change was partly applied: %+v", after)
	}

	// With a second administrator present the same operations are allowed, so the
	// rule is about the invariant and not about administrators being immortal.
	if _, err := svc.CreateUser(ctx, actor, "root3", testPassword, "admin"); err != nil {
		t.Fatalf("create a second administrator: %v", err)
	}
	if err := svc.SetUserDisabled(ctx, actor, root.ID, true); err != nil {
		t.Errorf("disabling one of two administrators: %v", err)
	}
}

func TestCannotResetAMorePrivilegedPassword(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()
	admin := fullAdmin()

	root := mustCreateUser(t, svc, admin, "root2", "admin")

	// This is the takeover route: a user administrator resetting the full
	// administrator's password and then signing in as it.
	err := svc.ResetUserPassword(ctx, limitedAdmin(), root.ID, "attacker-chosen-pw")
	if !errors.Is(err, ErrEscalation) {
		t.Fatalf("resetting a more privileged password: %v, want ErrEscalation", err)
	}

	// And it did not take effect.
	after, err := store.LoadUserByID(ctx, svc.store.DB(), root.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	ok, err := auth.VerifyPassword(after.PasswordHash, "attacker-chosen-pw")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if ok {
		t.Error("the refused reset changed the password anyway")
	}
}

func TestResetPasswordRevokesSessions(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()
	admin := fullAdmin()

	victim := mustCreateUser(t, svc, admin, "victim", "viewer")
	if err := svc.store.CreateAuthSession(ctx, auth.HashSessionToken("stolen-token"), victim.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}

	if err := svc.ResetUserPassword(ctx, admin, victim.ID, "a-fresh-password"); err != nil {
		t.Fatalf("reset: %v", err)
	}

	// A password reset that left the old sessions alive would not actually take
	// the account back from whoever had it.
	if _, err := svc.store.AuthSessionUser(ctx, auth.HashSessionToken("stolen-token"), time.Now()); err == nil {
		t.Error("a session survived the password reset")
	}
}

func TestChangeOwnPassword(t *testing.T) {
	svc, st := newService(t)
	ctx := context.Background()

	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	user, err := store.CreateUser(ctx, st.DB(), "self", hash, "viewer")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	if _, _, err := svc.ChangeOwnPassword(ctx, user.ID, "wrong", "a-brand-new-password", time.Hour); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("wrong current password: %v, want ErrWrongPassword", err)
	}
	if _, _, err := svc.ChangeOwnPassword(ctx, user.ID, testPassword, testPassword, time.Hour); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("unchanged password: %v, want ErrWeakPassword", err)
	}
	if _, _, err := svc.ChangeOwnPassword(ctx, user.ID, testPassword, "short", time.Hour); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("short new password: %v, want ErrWeakPassword", err)
	}

	// An existing session on another device, which must not survive.
	oldToken := auth.HashSessionToken("other-device")
	if err := st.CreateAuthSession(ctx, oldToken, user.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}

	token, expiresAt, err := svc.ChangeOwnPassword(ctx, user.ID, testPassword, "a-brand-new-password", time.Hour)
	if err != nil {
		t.Fatalf("change: %v", err)
	}
	if token == "" || !expiresAt.After(time.Now()) {
		t.Error("no usable session was issued")
	}

	// The new session works...
	if _, err := st.AuthSessionUser(ctx, auth.HashSessionToken(token), time.Now()); err != nil {
		t.Errorf("the freshly issued session does not work: %v", err)
	}
	// ...and the old ones do not.
	if _, err := st.AuthSessionUser(ctx, oldToken, time.Now()); err == nil {
		t.Error("a session on another device survived the password change")
	}

	// The new password is the one that works now.
	after, err := store.LoadUserByID(ctx, st.DB(), user.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	ok, err := auth.VerifyPassword(after.PasswordHash, "a-brand-new-password")
	if err != nil || !ok {
		t.Errorf("the new password does not verify: ok=%v err=%v", ok, err)
	}
}

func TestRoleEditingRules(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()
	admin := fullAdmin()

	// The all-permissions role is the anchor of the anti-lockout invariant, so it
	// cannot be narrowed.
	adminRole, err := store.LoadRole(ctx, svc.store.DB(), "admin")
	if err != nil {
		t.Fatalf("load admin role: %v", err)
	}
	narrowed := adminRole
	narrowed.AllPermissions = false
	narrowed.Permissions = []rbac.Permission{rbac.DashboardView}
	if err := svc.UpdateRole(ctx, admin, narrowed); !errors.Is(err, ErrImmutableRole) {
		t.Errorf("narrowing the administrator role: %v, want ErrImmutableRole", err)
	}

	// A limited user administrator cannot create a role holding more than it has.
	err = svc.CreateRole(ctx, limitedAdmin(), rbac.Role{
		Name: "overreach", AllInstances: true,
		Permissions: []rbac.Permission{rbac.UsersWrite, rbac.InstancesWrite},
	})
	if !errors.Is(err, ErrEscalation) {
		t.Errorf("creating an over-reaching role: %v, want ErrEscalation", err)
	}

	// Nor can it widen a scope to every instance. This needs a principal that is
	// actually scoped: the limited user administrator above is unrestricted and
	// therefore entitled to grant an unrestricted scope.
	if err := store.UpsertInstance(ctx, svc.store.DB(), store.InstanceRecord{
		Name: "paper", Address: "127.0.0.1:25566", Enabled: true, Weight: 1, Forwarding: "none",
	}); err != nil {
		t.Fatalf("create instance: %v", err)
	}

	err = svc.CreateRole(ctx, scopedUserAdmin("paper"), rbac.Role{
		Name: "wide", AllInstances: true, Permissions: []rbac.Permission{rbac.UsersView},
	})
	if !errors.Is(err, ErrEscalation) {
		t.Errorf("creating an unrestricted role from a restricted one: %v, want ErrEscalation", err)
	}

	// Narrowing stays within its authority, so it is allowed.
	if err := svc.CreateRole(ctx, scopedUserAdmin("paper"), rbac.Role{
		Name: "narrow", AllInstances: false, Instances: []string{"paper"},
		Permissions: []rbac.Permission{rbac.UsersView},
	}); err != nil {
		t.Errorf("creating a role within a restricted scope: %v", err)
	}

	// Within its own authority it can create and edit roles.
	if err := svc.CreateRole(ctx, limitedAdmin(), rbac.Role{
		Name: "assistant", AllInstances: true, Permissions: []rbac.Permission{rbac.UsersView},
	}); err != nil {
		t.Fatalf("creating a role within authority: %v", err)
	}
	if err := svc.UpdateRole(ctx, limitedAdmin(), rbac.Role{
		Name: "assistant", AllInstances: true,
		Permissions: []rbac.Permission{rbac.UsersView, rbac.DashboardView},
	}); err != nil {
		t.Fatalf("editing a role within authority: %v", err)
	}

	// Built-in roles cannot be deleted, whatever the actor.
	if err := svc.DeleteRole(ctx, admin, "viewer"); !errors.Is(err, store.ErrBuiltinRole) {
		t.Errorf("deleting a built-in role: %v, want ErrBuiltinRole", err)
	}
}

func TestCreateRoleCannotClaimBuiltin(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()

	// "built-in" is a property of the roles this build ships with, not something
	// a request can assert, or the delete protection could be claimed by anything.
	err := svc.CreateRole(ctx, fullAdmin(), rbac.Role{
		Name: "faker", Builtin: true, AllInstances: true,
		Permissions: []rbac.Permission{rbac.DashboardView},
	})
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	created, err := store.LoadRole(ctx, svc.store.DB(), "faker")
	if err != nil {
		t.Fatalf("load role: %v", err)
	}
	if created.Builtin {
		t.Error("a request was able to create a built-in role")
	}
}
