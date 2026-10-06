// Package rbac answers one question: what may this user do?
//
// It holds the permission vocabulary and the policy predicates, with no database
// and no HTTP. Keeping the rules here means they can be tested directly, and
// means the endpoints that enforce them cannot each grow their own slightly
// different version of "in scope".
package rbac

import "slices"

// Permission is a single capability. They are checked explicitly; there is no
// wildcard and no implication between them.
type Permission string

const (
	DashboardView  Permission = "dashboard.view"
	InstancesView  Permission = "instances.view"
	InstancesWrite Permission = "instances.write"
	RoutesView     Permission = "routes.view"
	RoutesWrite    Permission = "routes.write"
	LogsView       Permission = "logs.view"
	UsersView      Permission = "users.view"
	UsersWrite     Permission = "users.write"
)

// all is the complete vocabulary, in the order the panel presents it.
var all = []Permission{
	DashboardView,
	InstancesView,
	InstancesWrite,
	RoutesView,
	RoutesWrite,
	LogsView,
	UsersView,
	UsersWrite,
}

// AllPermissions returns every permission. Callers get a copy so that one of them
// sorting or trimming it cannot change what the vocabulary means.
func AllPermissions() []Permission {
	return append([]Permission(nil), all...)
}

// Valid reports whether p is a permission this build knows about. Stored values
// are checked against this so that a typo in a role cannot silently grant nothing.
func Valid(p Permission) bool { return slices.Contains(all, p) }

// Role is a named bundle of authority.
type Role struct {
	Name string
	// Builtin roles cannot be deleted.
	Builtin bool
	// AllPermissions means the role holds every permission, including ones added
	// in later releases. See migration0003 for why this is a flag.
	AllPermissions bool
	// AllInstances means the scope is every instance, including ones created
	// later. When false, Instances lists the permitted names.
	AllInstances bool
	Instances    []string
	Permissions  []Permission
}

// EffectivePermissions returns the permissions the role actually confers.
func (r Role) EffectivePermissions() []Permission {
	if r.AllPermissions {
		return AllPermissions()
	}
	return append([]Permission(nil), r.Permissions...)
}

func (r Role) has(p Permission) bool {
	if r.AllPermissions {
		return Valid(p)
	}
	return slices.Contains(r.Permissions, p)
}

// Principal is a user together with the authority their role gives them.
type Principal struct {
	UserID   int64
	Username string
	Role     Role
}

// NewPrincipal assembles a principal.
func NewPrincipal(userID int64, username string, role Role) *Principal {
	return &Principal{UserID: userID, Username: username, Role: role}
}

// Has reports whether the principal holds a permission.
func (p *Principal) Has(perm Permission) bool { return p.Role.has(perm) }

// AllPermissions reports whether the principal holds every permission.
func (p *Principal) AllPermissions() bool { return p.Role.AllPermissions }

// AllInstances reports whether the principal's scope is unrestricted.
func (p *Principal) AllInstances() bool { return p.Role.AllInstances }

// InScope reports whether an instance is inside the principal's scope. It says
// nothing about permissions: a principal with no instance permissions is still
// "in scope" for every instance.
func (p *Principal) InScope(instance string) bool {
	if p.Role.AllInstances {
		return true
	}
	return slices.Contains(p.Role.Instances, instance)
}

// CanSeeInstance reports whether the principal may see an instance.
func (p *Principal) CanSeeInstance(name string) bool {
	return p.Has(InstancesView) && p.InScope(name)
}

// CanWriteInstance reports whether the principal may change an instance.
func (p *Principal) CanWriteInstance(name string) bool {
	return p.Has(InstancesWrite) && p.InScope(name)
}

// CanCreateInstance reports whether the principal may add an instance.
//
// An unrestricted write permission is required. A scoped user cannot create one:
// the new instance would fall outside their own scope, so they would either be
// unable to manage what they just made, or creation would have to silently widen
// their scope. Neither is acceptable, so creation is simply not theirs to do.
func (p *Principal) CanCreateInstance() bool {
	return p.Has(InstancesWrite) && p.Role.AllInstances
}

// CanSeeRoute reports whether the principal may see a route.
//
// Every instance the route points at must be in scope. A route that points at
// anything out of scope is invisible in full rather than partially, which avoids
// the "visible but unopenable" middle state that makes a scoped UI confusing.
func (p *Principal) CanSeeRoute(targets []string) bool {
	return p.Has(RoutesView) && p.allTargetsInScope(targets)
}

// CanWriteRoute reports whether the principal may change a route.
func (p *Principal) CanWriteRoute(targets []string) bool {
	return p.Has(RoutesWrite) && p.allTargetsInScope(targets)
}

func (p *Principal) allTargetsInScope(targets []string) bool {
	for _, name := range targets {
		if !p.InScope(name) {
			return false
		}
	}
	return true
}

// CanGrant reports whether this principal may confer the given authority.
//
// A user with users.write must not be able to hand out more than they hold, or
// users.write would quietly be equivalent to full control. The rule is
// "granting is at most what you have":
//
//   - every permission granted must be one the principal holds
//   - if the grant is unrestricted, the principal's scope must be too
//   - every instance named must be in the principal's scope
func (p *Principal) CanGrant(role Role) bool {
	for _, perm := range role.EffectivePermissions() {
		if !p.Has(perm) {
			return false
		}
	}

	if role.AllInstances {
		return p.Role.AllInstances
	}
	for _, name := range role.Instances {
		if !p.InScope(name) {
			return false
		}
	}
	return true
}
