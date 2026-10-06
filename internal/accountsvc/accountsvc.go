// Package accountsvc administers panel accounts and roles.
//
// It exists to hold the rules that must not be re-derived at each call site: you
// may not grant authority you do not hold, you may not change your own role or
// disable yourself, and no change may leave the panel without an enabled
// administrator. Every one of those is checked inside the transaction that makes
// the change, so a refusal rolls it back rather than being a promise made
// afterwards.
package accountsvc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/SeaMite43981045/larxy/internal/auth"
	"github.com/SeaMite43981045/larxy/internal/rbac"
	"github.com/SeaMite43981045/larxy/internal/store"
)

// MinPasswordLength is the shortest password the panel accepts. It counts bytes,
// so a password of non-ASCII characters is comfortably longer than this suggests.
const MinPasswordLength = 10

// Failures the API turns into specific statuses. They are values rather than
// strings so the mapping does not depend on matching message text.
var (
	ErrWrongPassword = errors.New("the current password is incorrect")
	ErrWeakPassword  = fmt.Errorf("the password must be at least %d characters and must not be the username",
		MinPasswordLength)
	ErrLastAdmin     = errors.New("this would leave no enabled administrator, and nobody would be able to administer the panel")
	ErrSelfChange    = errors.New("you cannot change your own role, disable, or delete your own account")
	ErrEscalation    = errors.New("you cannot grant or modify authority beyond your own")
	ErrImmutableRole = errors.New("this role's permissions and instance scope cannot be changed")
	ErrUsernameTaken = errors.New("that username is already taken")
	ErrRenamed       = errors.New("accounts and roles cannot be renamed")
	ErrForbidden     = errors.New("you do not have permission to do that")
	ErrUnknownRole   = errors.New("that role does not exist")
)

// loadReferencedRole loads a role named by a request, distinguishing "no such
// role" from a database failure. Assigning an account to a role that does not
// exist is a bad request, not a missing resource.
func loadReferencedRole(ctx context.Context, q store.Querier, name string) (rbac.Role, error) {
	role, err := store.LoadRole(ctx, q, name)
	if errors.Is(err, store.ErrNotFound) {
		return rbac.Role{}, fmt.Errorf("%w: %q", ErrUnknownRole, name)
	}
	return role, err
}

// requirePermission checks that the actor holds a permission.
//
// This is separate from the escalation rules below, and both are needed:
// CanGrant answers "may I confer this authority", not "may I manage accounts at
// all". Without this check a role that merely happens to hold a superset of the
// target role's permissions could create accounts — which is how an operator,
// which has no user permissions whatsoever, was able to add users in testing.
func requirePermission(actor *rbac.Principal, perm rbac.Permission) error {
	if actor == nil || !actor.Has(perm) {
		return ErrForbidden
	}
	return nil
}

// Service administers accounts and roles.
type Service struct {
	store  *store.Store
	logger *slog.Logger
}

// New builds the service.
func New(st *store.Store, logger *slog.Logger) *Service {
	return &Service{store: st, logger: logger}
}

// ListUsers returns every account.
func (s *Service) ListUsers(ctx context.Context, actor *rbac.Principal) ([]store.User, error) {
	if err := requirePermission(actor, rbac.UsersView); err != nil {
		return nil, err
	}
	return store.ListUsers(ctx, s.store.DB())
}

// ListRoles returns every role.
func (s *Service) ListRoles(ctx context.Context, actor *rbac.Principal) ([]rbac.Role, error) {
	if err := requirePermission(actor, rbac.UsersView); err != nil {
		return nil, err
	}
	return store.ListRoles(ctx, s.store.DB())
}

// ChangeOwnPassword verifies the current password, replaces it, and revokes every
// session for the account.
//
// A new session is issued and returned rather than the current one being spared,
// so that changing a password signs out every other device. Rotating the session
// also means a session token captured before the change is worthless afterwards.
func (s *Service) ChangeOwnPassword(
	ctx context.Context,
	userID int64,
	current, next string,
	ttl time.Duration,
) (token string, expiresAt time.Time, err error) {
	user, err := store.LoadUserByID(ctx, s.store.DB(), userID)
	if err != nil {
		return "", time.Time{}, err
	}
	if strings.EqualFold(current, next) {
		return "", time.Time{}, fmt.Errorf("%w: the new password must differ from the current one", ErrWeakPassword)
	}

	ok, verifyErr := auth.VerifyPassword(user.PasswordHash, current)
	if verifyErr != nil {
		return "", time.Time{}, fmt.Errorf("stored password hash is unusable: %w", verifyErr)
	}
	if !ok {
		return "", time.Time{}, ErrWrongPassword
	}
	if err := validatePassword(user.Username, next); err != nil {
		return "", time.Time{}, err
	}

	hash, err := auth.HashPassword(next)
	if err != nil {
		return "", time.Time{}, err
	}

	err = s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := store.SetUserPassword(ctx, tx, userID, hash); err != nil {
			return err
		}
		// Every existing session dies here, including the caller's.
		return store.DeleteUserAuthSessionsQ(ctx, tx, userID)
	})
	if err != nil {
		return "", time.Time{}, err
	}

	token, tokenHash, err := auth.NewSessionToken()
	if err != nil {
		return "", time.Time{}, err
	}
	expiresAt = time.Now().Add(ttl)
	if err := s.store.CreateAuthSession(ctx, tokenHash, userID, expiresAt); err != nil {
		return "", time.Time{}, err
	}

	s.logger.Info("password changed", "username", user.Username)
	return token, expiresAt, nil
}

// CreateUser adds an account.
func (s *Service) CreateUser(
	ctx context.Context,
	actor *rbac.Principal,
	username, password, roleName string,
) (store.User, error) {
	if err := requirePermission(actor, rbac.UsersWrite); err != nil {
		return store.User{}, err
	}
	if username == "" {
		return store.User{}, errors.New("username is required")
	}
	if err := validatePassword(username, password); err != nil {
		return store.User{}, err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return store.User{}, err
	}

	var created store.User
	err = s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		role, err := loadReferencedRole(ctx, tx, roleName)
		if err != nil {
			return err
		}
		// Handing out more than you hold would make users.write equivalent to
		// full control.
		if err := assertCanGrant(actor, role); err != nil {
			return err
		}
		if _, err := store.LoadUserByUsername(ctx, tx, username); err == nil {
			return ErrUsernameTaken
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}

		created, err = store.CreateUser(ctx, tx, username, hash, roleName)
		return err
	})
	if err != nil {
		return store.User{}, err
	}

	s.logger.Info("account created", "actor", actor.Username, "username", username, "role", roleName)
	return created, nil
}

// SetUserRole moves an account to another role.
func (s *Service) SetUserRole(ctx context.Context, actor *rbac.Principal, targetID int64, roleName string) error {
	if err := requirePermission(actor, rbac.UsersWrite); err != nil {
		return err
	}
	if actor.UserID == targetID {
		// Changing your own role is how you escalate: grant yourself a wider
		// role, or avoid the check below by accident.
		return ErrSelfChange
	}

	var target string
	err := s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		user, err := store.LoadUserByID(ctx, tx, targetID)
		if err != nil {
			return err
		}
		target = user.Username

		role, err := loadReferencedRole(ctx, tx, roleName)
		if err != nil {
			return err
		}
		// Both the authority being given up and the authority being handed out
		// must be within the actor's own.
		if current, err := store.LoadRole(ctx, tx, user.RoleName); err != nil {
			return err
		} else if err := assertCanManage(actor, current); err != nil {
			return err
		}
		if err := assertCanGrant(actor, role); err != nil {
			return err
		}
		if err := store.SetUserRole(ctx, tx, targetID, roleName); err != nil {
			return err
		}
		return assertAdminRemains(ctx, tx)
	})
	if err != nil {
		return err
	}

	s.logger.Info("account role changed", "actor", actor.Username, "username", target, "role", roleName)
	return nil
}

// SetUserDisabled enables or disables an account.
func (s *Service) SetUserDisabled(ctx context.Context, actor *rbac.Principal, targetID int64, disabled bool) error {
	if err := requirePermission(actor, rbac.UsersWrite); err != nil {
		return err
	}
	if actor.UserID == targetID {
		return ErrSelfChange
	}

	var target string
	err := s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		user, err := store.LoadUserByID(ctx, tx, targetID)
		if err != nil {
			return err
		}
		target = user.Username
		role, err := store.LoadRole(ctx, tx, user.RoleName)
		if err != nil {
			return err
		}
		if err := assertCanManage(actor, role); err != nil {
			return err
		}
		if err := store.SetUserDisabled(ctx, tx, targetID, disabled); err != nil {
			return err
		}
		return assertAdminRemains(ctx, tx)
	})
	if err != nil {
		return err
	}

	s.logger.Info("account disabled state changed",
		"actor", actor.Username, "username", target, "disabled", disabled)
	return nil
}

// ResetUserPassword sets another account's password and signs that account out
// everywhere.
func (s *Service) ResetUserPassword(ctx context.Context, actor *rbac.Principal, targetID int64, password string) error {
	if err := requirePermission(actor, rbac.UsersWrite); err != nil {
		return err
	}
	var target string
	err := s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		user, err := store.LoadUserByID(ctx, tx, targetID)
		if err != nil {
			return err
		}
		target = user.Username

		role, err := store.LoadRole(ctx, tx, user.RoleName)
		if err != nil {
			return err
		}
		// Resetting a password is taking over the account, so it cannot be done
		// to someone more privileged than the actor. Without this, anyone with
		// users.write could take over the administrator by resetting its
		// password.
		if err := assertCanManage(actor, role); err != nil {
			return err
		}
		if err := validatePassword(user.Username, password); err != nil {
			return err
		}

		hash, err := auth.HashPassword(password)
		if err != nil {
			return err
		}
		if err := store.SetUserPassword(ctx, tx, targetID, hash); err != nil {
			return err
		}
		return store.DeleteUserAuthSessionsQ(ctx, tx, targetID)
	})
	if err != nil {
		return err
	}

	s.logger.Info("account password reset", "actor", actor.Username, "username", target)
	return nil
}

// DeleteUser removes an account.
func (s *Service) DeleteUser(ctx context.Context, actor *rbac.Principal, targetID int64) error {
	if err := requirePermission(actor, rbac.UsersWrite); err != nil {
		return err
	}
	if actor.UserID == targetID {
		return ErrSelfChange
	}

	var target string
	err := s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		user, err := store.LoadUserByID(ctx, tx, targetID)
		if err != nil {
			return err
		}
		target = user.Username
		role, err := store.LoadRole(ctx, tx, user.RoleName)
		if err != nil {
			return err
		}
		if err := assertCanManage(actor, role); err != nil {
			return err
		}
		if err := store.DeleteUser(ctx, tx, targetID); err != nil {
			return err
		}
		return assertAdminRemains(ctx, tx)
	})
	if err != nil {
		return err
	}

	s.logger.Info("account deleted", "actor", actor.Username, "username", target)
	return nil
}

// CreateRole adds a role.
func (s *Service) CreateRole(ctx context.Context, actor *rbac.Principal, role rbac.Role) error {
	if err := requirePermission(actor, rbac.UsersWrite); err != nil {
		return err
	}
	if role.Name == "" {
		return errors.New("role name is required")
	}
	// A new role is never built-in, whatever the caller asked for: built-in is a
	// property of the roles this build ships with.
	role.Builtin = false

	return s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := store.LoadRole(ctx, tx, role.Name); err == nil {
			return fmt.Errorf("role %q already exists", role.Name)
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err := assertCanGrant(actor, role); err != nil {
			return err
		}
		if err := store.UpsertRole(ctx, tx, role); err != nil {
			return err
		}
		return nil
	})
}

// UpdateRole replaces a role's permissions and instance scope.
func (s *Service) UpdateRole(ctx context.Context, actor *rbac.Principal, role rbac.Role) error {
	if err := requirePermission(actor, rbac.UsersWrite); err != nil {
		return err
	}
	return s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		existing, err := store.LoadRole(ctx, tx, role.Name)
		if err != nil {
			return err
		}
		if existing.AllPermissions {
			// The role holding every permission is the anchor of the anti-lockout
			// invariant. If it could be narrowed, the invariant would depend on
			// reasoning about what someone might do to it.
			return ErrImmutableRole
		}
		if err := assertCanManage(actor, existing); err != nil {
			return err
		}
		if err := assertCanGrant(actor, role); err != nil {
			return err
		}

		// Name and built-in flag are not editable, whatever the request said.
		role.Builtin = existing.Builtin
		// No administrator-count check here, deliberately: this operation cannot
		// reduce it. An all-permissions role cannot be narrowed (above), and no
		// user row is touched, so the invariant is not at risk.
		return store.UpsertRole(ctx, tx, role)
	})
}

// DeleteRole removes a role.
func (s *Service) DeleteRole(ctx context.Context, actor *rbac.Principal, name string) error {
	if err := requirePermission(actor, rbac.UsersWrite); err != nil {
		return err
	}
	err := s.store.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		role, err := store.LoadRole(ctx, tx, name)
		if err != nil {
			return err
		}
		if err := assertCanManage(actor, role); err != nil {
			return err
		}
		return store.DeleteRole(ctx, tx, name)
	})
	if err != nil {
		return err
	}

	s.logger.Info("role deleted", "actor", actor.Username, "role", name)
	return nil
}

// assertCanGrant enforces "granting is at most what you hold".
func assertCanGrant(actor *rbac.Principal, role rbac.Role) error {
	if !actor.CanGrant(role) {
		return ErrEscalation
	}
	return nil
}

// assertCanManage checks that an existing role is within the actor's authority.
//
// It uses the same rule as granting, and for the same reason: being able to
// modify a role, reset the password of somebody holding it, or disable them, are
// all ways of wielding that role's authority.
func assertCanManage(actor *rbac.Principal, role rbac.Role) error {
	if !actor.CanGrant(role) {
		return ErrEscalation
	}
	return nil
}

// assertAdminRemains refuses a change that would leave nobody able to administer
// the panel. Running inside the caller's transaction means returning an error
// rolls the change back, so the state that must never exist never commits.
func assertAdminRemains(ctx context.Context, tx *sql.Tx) error {
	n, err := store.CountEnabledFullAdmins(ctx, tx)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLastAdmin
	}
	return nil
}

func validatePassword(username, password string) error {
	if len(password) < MinPasswordLength {
		return ErrWeakPassword
	}
	if strings.EqualFold(password, username) {
		return ErrWeakPassword
	}
	return nil
}
