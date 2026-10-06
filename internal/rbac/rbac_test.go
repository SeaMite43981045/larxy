package rbac

import (
	"reflect"
	"testing"
)

func role(perms ...Permission) Role {
	return Role{Name: "custom", Permissions: perms, AllInstances: true}
}

func scoped(instances []string, perms ...Permission) Role {
	return Role{Name: "scoped", Permissions: perms, AllInstances: false, Instances: instances}
}

func adminRole() Role {
	return Role{Name: "admin", Builtin: true, AllPermissions: true, AllInstances: true}
}

func TestAllPermissionsRoleHoldsEverything(t *testing.T) {
	p := NewPrincipal(1, "root", adminRole())

	// The point of all_permissions: a capability added in a later release is held
	// by admin without touching a stored list.
	for _, perm := range AllPermissions() {
		if !p.Has(perm) {
			t.Errorf("admin does not hold %s", perm)
		}
	}
	// Even one this build does not know about, because Valid gates it: a role
	// flagged all_permissions cannot hold an invented permission string.
	if p.Has(Permission("made.up")) {
		t.Error("admin holds a permission that does not exist")
	}
	if !p.AllPermissions() || !p.AllInstances() {
		t.Error("admin should be unrestricted")
	}
}

func TestOperatorAndViewer(t *testing.T) {
	viewer := NewPrincipal(2, "v", role(DashboardView, InstancesView, RoutesView, LogsView))
	if !viewer.Has(InstancesView) {
		t.Error("viewer cannot see instances")
	}
	if viewer.Has(InstancesWrite) {
		t.Error("viewer can write instances")
	}
	if viewer.CanWriteInstance("paper") {
		t.Error("viewer can write an instance")
	}
	if !viewer.CanSeeInstance("paper") {
		t.Error("viewer cannot see an instance")
	}

	operator := NewPrincipal(3, "o", role(DashboardView, InstancesView, InstancesWrite,
		RoutesView, RoutesWrite, LogsView))
	if !operator.CanWriteInstance("paper") || !operator.CanWriteRoute([]string{"paper"}) {
		t.Error("operator cannot write configuration")
	}
	if operator.Has(UsersView) || operator.Has(UsersWrite) {
		t.Error("operator holds user permissions it should not")
	}
	if !operator.CanCreateInstance() {
		t.Error("operator should be able to create an instance")
	}
}

func TestScopedPermissions(t *testing.T) {
	p := NewPrincipal(4, "scoped", scoped([]string{"paper"}, InstancesView, InstancesWrite, RoutesView, RoutesWrite))

	if !p.CanSeeInstance("paper") || !p.CanWriteInstance("paper") {
		t.Error("the instance in scope is not accessible")
	}
	if p.CanSeeInstance("survival") || p.CanWriteInstance("survival") {
		t.Error("an instance out of scope is accessible")
	}
	if p.AllInstances() {
		t.Error("scope should not be unrestricted")
	}
}

func TestScopedPrincipalCannotCreateInstances(t *testing.T) {
	p := NewPrincipal(5, "scoped", scoped([]string{"paper"}, InstancesWrite))

	// Creating would produce an instance outside the creator's own scope.
	if p.CanCreateInstance() {
		t.Error("a scoped principal was allowed to create an instance")
	}

	unrestricted := NewPrincipal(6, "op", role(InstancesWrite))
	if !unrestricted.CanCreateInstance() {
		t.Error("an unrestricted writer was refused")
	}
}

func TestRouteVisibilityRequiresEveryTargetInScope(t *testing.T) {
	p := NewPrincipal(7, "scoped", scoped([]string{"paper", "lobby"}, RoutesView, RoutesWrite))

	if !p.CanSeeRoute([]string{"paper"}) {
		t.Error("a route entirely in scope is not visible")
	}
	if !p.CanSeeRoute([]string{"paper", "lobby"}) {
		t.Error("a route entirely in scope is not visible")
	}
	// One target out of scope hides the route completely, rather than showing a
	// route the user cannot act on.
	if p.CanSeeRoute([]string{"paper", "survival"}) {
		t.Error("a route pointing outside the scope is visible")
	}
	if p.CanWriteRoute([]string{"paper", "survival"}) {
		t.Error("a route pointing outside the scope is writable")
	}

	// A route with no targets is vacuously in scope, which follows from the rule
	// as written ("every referenced instance") rather than being a decision. Such
	// a route cannot exist — validation requires at least one instance and the
	// foreign key enforces it — so this only pins the reading of the rule down.
	if !p.CanSeeRoute(nil) {
		t.Error("a route with no targets should be vacuously in scope")
	}
}

func TestRouteVisibilityAlsoNeedsThePermission(t *testing.T) {
	// In scope for every instance, but no route permission at all.
	p := NewPrincipal(8, "noperm", Role{Name: "x", AllInstances: true})
	if p.CanSeeRoute([]string{"paper"}) {
		t.Error("a principal without routes.view saw a route")
	}
	if p.CanWriteRoute([]string{"paper"}) {
		t.Error("a principal without routes.write wrote a route")
	}
}

func TestCanGrantIsAtMostWhatYouHold(t *testing.T) {
	operator := NewPrincipal(9, "op", role(DashboardView, InstancesView, InstancesWrite,
		RoutesView, RoutesWrite, LogsView))

	// Delegating something you hold is fine.
	if !operator.CanGrant(role(InstancesView, RoutesView)) {
		t.Error("operator could not grant permissions it holds")
	}
	// Delegating something you do not hold is not. Without this, users.write
	// would be equivalent to full control.
	if operator.CanGrant(role(UsersWrite)) {
		t.Error("operator granted users.write, which it does not hold")
	}
	if operator.CanGrant(role(DashboardView, UsersView)) {
		t.Error("operator granted users.view, which it does not hold")
	}
}

func TestCanGrantRespectsInstanceScope(t *testing.T) {
	scopedAdmin := NewPrincipal(10, "sa", scoped([]string{"paper"}, UsersWrite, InstancesView, InstancesWrite))

	if !scopedAdmin.CanGrant(scoped([]string{"paper"}, InstancesView)) {
		t.Error("could not grant within its own scope")
	}
	if scopedAdmin.CanGrant(scoped([]string{"survival"}, InstancesView)) {
		t.Error("granted an instance outside its scope")
	}
	// Widening to every instance is escalation even though the permission is held.
	if scopedAdmin.CanGrant(role(InstancesView)) {
		t.Error("granted an unrestricted scope from a restricted one")
	}
}

func TestCanGrantAllowsNarrowingFromUnrestricted(t *testing.T) {
	admin := NewPrincipal(11, "root", adminRole())

	if !admin.CanGrant(role(UsersView)) {
		t.Error("admin could not grant a permission it holds")
	}
	if !admin.CanGrant(scoped([]string{"paper"}, InstancesView)) {
		t.Error("admin could not grant a narrower scope")
	}
	if !admin.CanGrant(adminRole()) {
		t.Error("admin could not grant an equivalent role")
	}
}

func TestValidRejectsInventedPermissions(t *testing.T) {
	if !Valid(UsersWrite) {
		t.Error("a real permission was rejected")
	}
	if Valid("users.destroy") {
		t.Error("an invented permission was accepted")
	}
	if Valid("") {
		t.Error("the empty permission was accepted")
	}
}

func TestAllPermissionsReturnsACopy(t *testing.T) {
	first := AllPermissions()
	first[0] = "tampered"

	// A caller mutating the slice it got must not change the vocabulary.
	if AllPermissions()[0] == "tampered" {
		t.Error("AllPermissions hands out its backing array")
	}
}

func TestEffectivePermissionsForAStoredRole(t *testing.T) {
	r := role(InstancesView, RoutesView)
	got := r.EffectivePermissions()
	if !reflect.DeepEqual(got, []Permission{InstancesView, RoutesView}) {
		t.Errorf("EffectivePermissions = %v", got)
	}

	// And it is a copy, so editing it does not edit the role.
	got[0] = "tampered"
	if r.EffectivePermissions()[0] != InstancesView {
		t.Error("EffectivePermissions exposes the role's own slice")
	}

	if len(adminRole().EffectivePermissions()) != len(AllPermissions()) {
		t.Error("an all_permissions role should be equivalent to the full list")
	}
}
