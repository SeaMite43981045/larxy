package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/SeaMite43981045/larxy/internal/auth"
	"github.com/SeaMite43981045/larxy/internal/store"
)

type userDTO struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

func toUserDTO(u store.User) userDTO {
	return userDTO{ID: u.ID, Username: u.Username}
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	User      userDTO   `json:"user"`
	ExpiresAt time.Time `json:"expires_at"`
}

// dummyHash is verified against when the username is unknown, so that a failed
// login costs the same time whether or not the account exists. Without it, the
// response time alone would enumerate valid usernames.
var dummyHash = func() string {
	h, err := auth.HashPassword("larxy-timing-equaliser")
	if err != nil {
		// Hashing only fails if the system CSPRNG is broken, in which case
		// nothing else here is safe either.
		panic("auth: cannot initialise dummy hash: " + err.Error())
	}
	return h
}()

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	ip := s.clientIP(r)

	if !s.loginLimiter.allowFailure(ip, now) {
		s.logger.Warn("login rejected by rate limit", "client_ip", ip)
		writeError(w, s.logger, http.StatusTooManyRequests,
			"too many failed login attempts, try again later")
		return
	}

	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.Username == "" || req.Password == "" {
		writeError(w, s.logger, http.StatusBadRequest, "username and password are required")
		return
	}

	user, err := s.store.UserByUsername(r.Context(), req.Username)
	switch {
	case err == nil:
		ok, verifyErr := auth.VerifyPassword(user.PasswordHash, req.Password)
		if verifyErr != nil {
			s.logger.Error("stored password hash is unusable",
				"username", user.Username, "error", verifyErr)
			writeError(w, s.logger, http.StatusInternalServerError,
				"stored password hash is invalid; reset the administrator password")
			return
		}
		if !ok {
			s.loginLimiter.recordFailure(ip, now)
			s.logger.Warn("login failed", "username", user.Username, "client_ip", ip)
			writeError(w, s.logger, http.StatusUnauthorized, "invalid username or password")
			return
		}
	case errors.Is(err, store.ErrNotFound):
		// Burn equivalent CPU before answering, to keep the timing flat.
		_, _ = auth.VerifyPassword(dummyHash, req.Password)
		s.loginLimiter.recordFailure(ip, now)
		s.logger.Warn("login failed", "username", req.Username, "client_ip", ip, "reason", "unknown user")
		writeError(w, s.logger, http.StatusUnauthorized, "invalid username or password")
		return
	default:
		s.logger.Error("look up user failed", "username", req.Username, "error", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal error")
		return
	}

	token, tokenHash, err := auth.NewSessionToken()
	if err != nil {
		s.logger.Error("generate session token failed", "error", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal error")
		return
	}
	expiresAt := now.Add(s.sessionTTL)
	if err := s.store.CreateAuthSession(r.Context(), tokenHash, user.ID, expiresAt); err != nil {
		s.logger.Error("create session failed", "error", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal error")
		return
	}

	s.loginLimiter.reset(ip)
	s.setSessionCookie(w, r, token, expiresAt)
	s.logger.Info("login succeeded", "username", user.Username, "client_ip", ip)
	writeJSON(w, s.logger, http.StatusOK, loginResponse{User: toUserDTO(user), ExpiresAt: expiresAt})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.SessionCookieName); err == nil && c.Value != "" {
		if err := s.store.DeleteAuthSession(r.Context(), auth.HashSessionToken(c.Value)); err != nil {
			s.logger.Error("delete session failed", "error", err)
		}
	}
	s.clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, s.logger, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, s.logger, http.StatusOK, toUserDTO(user))
}

// setSessionCookie issues the session cookie.
//
// SameSite=Lax rather than Strict: Strict makes the panel look logged out when
// reached from an external link, which reads as a bug. Lax still blocks the
// cross-site POSTs that CSRF relies on, and CrossOriginProtection covers the
// rest. Domain is deliberately unset, so the cookie cannot leak to subdomains.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expiresAt time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  expiresAt,
		MaxAge:   int(s.sessionTTL.Seconds()),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}
