package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/SeaMite43981045/larxy/internal/accountsvc"
	"github.com/SeaMite43981045/larxy/internal/rbac"
	"github.com/SeaMite43981045/larxy/internal/store"
)

// principalFromContext returns who is asking and what they may do.
func principalFromContext(ctx context.Context) (*rbac.Principal, bool) {
	p, ok := ctx.Value(ctxKeyPrincipal).(*rbac.Principal)
	return p, ok
}

// mustPrincipal returns the principal, which requireAuth guarantees is present.
// A handler reachable without it would be a routing mistake, so an empty
// principal (which can do nothing) is the safe fallback rather than a panic in
// production.
func mustPrincipal(r *http.Request) *rbac.Principal {
	if p, ok := principalFromContext(r.Context()); ok {
		return p
	}
	return rbac.NewPrincipal(0, "", rbac.Role{})
}

// requirePermission refuses a request whose principal lacks a permission.
//
// It is applied per route rather than inferred from the path, so that adding an
// endpoint means stating what it needs. A rule derived from the URL shape would
// silently grant whatever a future path happens to look like.
func (s *Server) requirePermission(perm rbac.Permission, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal := mustPrincipal(r)
		if !principal.Has(perm) {
			s.logger.Warn("request refused: missing permission",
				"user", principal.Username, "permission", string(perm),
				"method", r.Method, "path", r.URL.Path)
			writeError(w, s.logger, http.StatusForbidden,
				"your role does not include the "+string(perm)+" permission")
			return
		}
		next(w, r)
	}
}

// writeAccountError maps an account or role failure to a status the caller can
// act on: theirs to fix (400), not permitted (403), in the way (409), missing
// (404), or a fault here (500).
func (s *Server) writeAccountError(w http.ResponseWriter, err error) {
	var roleInUse *store.RoleInUseError

	switch {
	case errors.Is(err, accountsvc.ErrForbidden),
		errors.Is(err, accountsvc.ErrEscalation):
		writeError(w, s.logger, http.StatusForbidden, err.Error())

	case errors.Is(err, accountsvc.ErrWrongPassword),
		errors.Is(err, accountsvc.ErrWeakPassword),
		errors.Is(err, accountsvc.ErrSelfChange),
		errors.Is(err, accountsvc.ErrImmutableRole),
		errors.Is(err, accountsvc.ErrRenamed),
		errors.Is(err, accountsvc.ErrUnknownRole):
		writeError(w, s.logger, http.StatusBadRequest, err.Error())

	case errors.Is(err, accountsvc.ErrLastAdmin),
		errors.Is(err, accountsvc.ErrUsernameTaken),
		errors.Is(err, store.ErrBuiltinRole):
		writeError(w, s.logger, http.StatusConflict, err.Error())

	case errors.As(err, &roleInUse):
		writeJSON(w, s.logger, http.StatusConflict, map[string]any{
			"error": roleInUse.Error(),
			"role":  roleInUse.Role,
			"users": roleInUse.Users,
		})

	case errors.Is(err, store.ErrNotFound):
		writeError(w, s.logger, http.StatusNotFound, "not found")

	default:
		s.logger.Error("account operation failed", "error", err)
		writeError(w, s.logger, http.StatusInternalServerError,
			"the change could not be saved; see the server log")
	}
}

// requireAccounts reports whether this process can administer accounts.
func (s *Server) requireAccounts(w http.ResponseWriter) bool {
	if s.accounts == nil {
		writeError(w, s.logger, http.StatusServiceUnavailable,
			"account management is not available in this process")
		return false
	}
	return true
}
