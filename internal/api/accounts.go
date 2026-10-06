package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/SeaMite43981045/larxy/internal/rbac"
)

// userView is an account as the panel sees it.
type userView struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Disabled bool   `json:"disabled"`
	// IsSelf is reported so the panel can disable the controls that would be
	// refused anyway, rather than letting the operator discover the rule by being
	// told no.
	IsSelf    bool      `json:"is_self"`
	CreatedAt time.Time `json:"created_at"`
}

// roleView is a role as the panel sees it.
type roleView struct {
	Name           string   `json:"name"`
	Builtin        bool     `json:"builtin"`
	AllPermissions bool     `json:"all_permissions"`
	AllInstances   bool     `json:"all_instances"`
	Instances      []string `json:"instances"`
	Permissions    []string `json:"permissions"`
	// EffectivePermissions is what the role actually confers. For the
	// all-permissions role that is the whole vocabulary, which is not the same as
	// its (empty) stored list, and showing the stored list would make the
	// administrator look like it can do nothing.
	EffectivePermissions []string `json:"effective_permissions"`
	// UserCount lets the panel warn before offering a delete that would be refused.
	UserCount int `json:"user_count"`
}

func stringsOf(perms []rbac.Permission) []string {
	out := make([]string, 0, len(perms))
	for _, p := range perms {
		out = append(out, string(p))
	}
	return out
}

func (s *Server) userViews(ctx context.Context, actor *rbac.Principal) ([]userView, error) {
	users, err := s.accounts.ListUsers(ctx, actor)
	if err != nil {
		return nil, err
	}
	out := make([]userView, 0, len(users))
	for _, u := range users {
		out = append(out, userView{
			ID:        u.ID,
			Username:  u.Username,
			Role:      u.RoleName,
			Disabled:  u.Disabled,
			IsSelf:    u.ID == actor.UserID,
			CreatedAt: u.CreatedAt,
		})
	}
	return out, nil
}

func (s *Server) roleViews(ctx context.Context, actor *rbac.Principal) ([]roleView, error) {
	roles, err := s.accounts.ListRoles(ctx, actor)
	if err != nil {
		return nil, err
	}
	users, err := s.accounts.ListUsers(ctx, actor)
	if err != nil {
		return nil, err
	}

	holders := make(map[string]int, len(roles))
	for _, u := range users {
		holders[u.RoleName]++
	}

	out := make([]roleView, 0, len(roles))
	for _, role := range roles {
		out = append(out, roleView{
			Name:                 role.Name,
			Builtin:              role.Builtin,
			AllPermissions:       role.AllPermissions,
			AllInstances:         role.AllInstances,
			Instances:            nonNilStrings(role.Instances),
			Permissions:          stringsOf(role.Permissions),
			EffectivePermissions: stringsOf(role.EffectivePermissions()),
			UserCount:            holders[role.Name],
		})
	}
	return out, nil
}

func (s *Server) respondUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.userViews(r.Context(), mustPrincipal(r))
	if err != nil {
		s.writeAccountError(w, err)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) respondRoles(w http.ResponseWriter, r *http.Request) {
	roles, err := s.roleViews(r.Context(), mustPrincipal(r))
	if err != nil {
		s.writeAccountError(w, err)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"roles":       roles,
		"permissions": stringsOf(rbac.AllPermissions()),
	})
}

// handleListUsers returns accounts together with the roles and the permission
// vocabulary, so opening the user page is one request rather than three.
func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	actor := mustPrincipal(r)
	users, err := s.userViews(r.Context(), actor)
	if err != nil {
		s.writeAccountError(w, err)
		return
	}
	roles, err := s.roleViews(r.Context(), actor)
	if err != nil {
		s.writeAccountError(w, err)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"users":       users,
		"roles":       roles,
		"permissions": stringsOf(rbac.AllPermissions()),
	})
}

type createUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	var req createUserRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	actor := mustPrincipal(r)
	if _, err := s.accounts.CreateUser(r.Context(), actor, req.Username, req.Password, req.Role); err != nil {
		s.writeAccountError(w, err)
		return
	}
	s.respondUsers(w, r)
}

type updateUserRequest struct {
	// Pointers so an omitted field keeps its current value, which is what makes a
	// partial update safe.
	Role     *string `json:"role"`
	Disabled *bool   `json:"disabled"`
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	id, ok := s.userIDFromPath(w, r)
	if !ok {
		return
	}

	var req updateUserRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	actor := mustPrincipal(r)

	if req.Role != nil {
		if err := s.accounts.SetUserRole(r.Context(), actor, id, *req.Role); err != nil {
			s.writeAccountError(w, err)
			return
		}
	}
	if req.Disabled != nil {
		if err := s.accounts.SetUserDisabled(r.Context(), actor, id, *req.Disabled); err != nil {
			s.writeAccountError(w, err)
			return
		}
	}
	s.respondUsers(w, r)
}

type resetPasswordRequest struct {
	Password string `json:"password"`
}

func (s *Server) handleResetUserPassword(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	id, ok := s.userIDFromPath(w, r)
	if !ok {
		return
	}

	var req resetPasswordRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if err := s.accounts.ResetUserPassword(r.Context(), mustPrincipal(r), id, req.Password); err != nil {
		s.writeAccountError(w, err)
		return
	}
	s.respondUsers(w, r)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	id, ok := s.userIDFromPath(w, r)
	if !ok {
		return
	}
	if err := s.accounts.DeleteUser(r.Context(), mustPrincipal(r), id); err != nil {
		s.writeAccountError(w, err)
		return
	}
	s.respondUsers(w, r)
}

func (s *Server) userIDFromPath(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, s.logger, http.StatusBadRequest, "invalid account id")
		return 0, false
	}
	return id, true
}

// ---- roles ------------------------------------------------------------------

type roleRequest struct {
	Name         string   `json:"name"`
	Permissions  []string `json:"permissions"`
	AllInstances *bool    `json:"all_instances"`
	Instances    []string `json:"instances"`
}

// badPermissionError is answered as a bad request rather than being stored: a
// permission this build does not know would grant nothing at all, and the symptom
// — a permission that appears set but does not work — is hard to trace to a typo.
type badPermissionError struct{ Permission string }

func (e *badPermissionError) Error() string {
	return "unknown permission: " + e.Permission
}

func (req roleRequest) toRole(name string) (rbac.Role, error) {
	role := rbac.Role{
		Name:        name,
		Permissions: make([]rbac.Permission, 0, len(req.Permissions)),
	}
	for _, p := range req.Permissions {
		perm := rbac.Permission(p)
		if !rbac.Valid(perm) {
			return rbac.Role{}, &badPermissionError{Permission: p}
		}
		role.Permissions = append(role.Permissions, perm)
	}
	// An omitted flag means "every instance", matching the column default and the
	// harmless reading: a role that says nothing about scope should not end up
	// scoped to nothing.
	if req.AllInstances != nil {
		role.AllInstances = *req.AllInstances
	} else {
		role.AllInstances = true
	}
	role.Instances = req.Instances
	return role, nil
}

func (s *Server) handleListRoles(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	s.respondRoles(w, r)
}

func (s *Server) handleCreateRole(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	var req roleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Name == "" {
		writeError(w, s.logger, http.StatusBadRequest, "a role name is required")
		return
	}
	role, err := req.toRole(req.Name)
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.accounts.CreateRole(r.Context(), mustPrincipal(r), role); err != nil {
		s.writeAccountError(w, err)
		return
	}
	s.respondRoles(w, r)
}

func (s *Server) handleUpdateRole(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	var req roleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	// The name is part of the path and cannot be changed: accounts reference it.
	name := r.PathValue("name")
	if req.Name != "" && req.Name != name {
		writeError(w, s.logger, http.StatusBadRequest,
			"a role cannot be renamed: name must match the URL")
		return
	}
	role, err := req.toRole(name)
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.accounts.UpdateRole(r.Context(), mustPrincipal(r), role); err != nil {
		s.writeAccountError(w, err)
		return
	}
	s.respondRoles(w, r)
}

func (s *Server) handleDeleteRole(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	if err := s.accounts.DeleteRole(r.Context(), mustPrincipal(r), r.PathValue("name")); err != nil {
		s.writeAccountError(w, err)
		return
	}
	s.respondRoles(w, r)
}

// ---- own password -----------------------------------------------------------

type changePasswordRequest struct {
	Current string `json:"current"`
	Next    string `json:"next"`
}

// handleChangeOwnPassword replaces the caller's password and rotates their
// session.
//
// The new session is set as a cookie here rather than left to the caller, because
// changing a password revokes every session including this one: without this, the
// person who just changed their password would be signed out by doing so.
func (s *Server) handleChangeOwnPassword(w http.ResponseWriter, r *http.Request) {
	if !s.requireAccounts(w) {
		return
	}
	var req changePasswordRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	principal := mustPrincipal(r)
	token, expiresAt, err := s.accounts.ChangeOwnPassword(
		r.Context(), principal.UserID, req.Current, req.Next, s.sessionTTL)
	if err != nil {
		s.writeAccountError(w, err)
		return
	}

	s.setSessionCookie(w, r, token, expiresAt)
	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"expires_at": expiresAt,
		"rotated":    true,
	})
}
