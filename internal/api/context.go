package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/SeaMite43981045/larxy/internal/auth"
	"github.com/SeaMite43981045/larxy/internal/store"
)

type ctxKey int

const (
	ctxKeyUser ctxKey = iota
	ctxKeyClientIP
	ctxKeyScheme
	ctxKeyPrincipal
)

// peerIsTrusted reports whether the immediate TCP peer is a configured reverse
// proxy. Forwarding headers are only honoured for trusted peers: otherwise any
// client could claim an arbitrary source address or scheme.
func (s *Server) peerIsTrusted(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, n := range s.trustedProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// clientIP returns the address larxy should attribute the request to: the
// left-most X-Forwarded-For entry when the peer is a trusted proxy, otherwise
// the socket peer.
func (s *Server) clientIP(r *http.Request) string {
	if s.peerIsTrusted(r) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if first, _, ok := strings.Cut(xff, ","); ok {
				return strings.TrimSpace(first)
			}
			return strings.TrimSpace(xff)
		}
		if rip := r.Header.Get("X-Real-IP"); rip != "" {
			return strings.TrimSpace(rip)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// requestScheme reports the scheme the browser actually used. Behind a
// TLS-terminating reverse proxy the Go server only ever sees plain HTTP, so the
// X-Forwarded-Proto header from a trusted peer is what determines whether the
// session cookie may be marked Secure.
func (s *Server) requestScheme(r *http.Request) string {
	if s.peerIsTrusted(r) {
		if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
			if i := strings.IndexByte(proto, ','); i >= 0 {
				proto = proto[:i]
			}
			if p := strings.ToLower(strings.TrimSpace(proto)); p == "https" || p == "http" {
				return p
			}
		}
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// cookieSecure decides the session cookie's Secure attribute from the observed
// scheme, so the same binary works both behind nginx with TLS and on plain
// loopback during development.
func (s *Server) cookieSecure(r *http.Request) bool {
	return s.requestScheme(r) == "https"
}

func (s *Server) withRequestInfo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), ctxKeyClientIP, s.clientIP(r))
		ctx = context.WithValue(ctx, ctxKeyScheme, s.requestScheme(r))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireAuth resolves the session cookie and rejects the request when the
// session is missing, unknown, expired, or belongs to a disabled account.
//
// It resolves the principal as well as the user, because every permission check
// reads the principal and doing it in one place means no handler can forget to.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, _, ok := s.currentUser(r)
		if !ok {
			writeError(w, s.logger, http.StatusUnauthorized, "authentication required")
			return
		}

		principal, err := store.LoadPrincipal(r.Context(), s.store.DB(), user.ID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			// The account was disabled or deleted while the session was still
			// valid. Treated as unauthenticated, which is what it now is.
			writeError(w, s.logger, http.StatusUnauthorized, "authentication required")
			return
		case err != nil:
			s.logger.Error("load principal failed", "user", user.Username, "error", err)
			writeError(w, s.logger, http.StatusInternalServerError, "internal error")
			return
		}

		ctx := context.WithValue(r.Context(), ctxKeyUser, user)
		ctx = context.WithValue(ctx, ctxKeyPrincipal, principal)
		next(w, r.WithContext(ctx))
	}
}

// currentUser reads the session cookie and resolves it. The boolean return
// distinguishes "no valid session" from an internal error, which callers
// deliberately treat the same way for the client.
func (s *Server) currentUser(r *http.Request) (store.User, string, bool) {
	c, err := r.Cookie(auth.SessionCookieName)
	if err != nil || c.Value == "" {
		return store.User{}, "", false
	}
	hash := auth.HashSessionToken(c.Value)
	user, err := s.store.AuthSessionUser(r.Context(), hash, s.now())
	if err != nil {
		return store.User{}, "", false
	}
	if err := s.store.TouchAuthSession(r.Context(), hash, s.now()); err != nil {
		s.logger.Debug("touch session failed", "error", err)
	}
	return user, hash, true
}

func userFromContext(ctx context.Context) (store.User, bool) {
	u, ok := ctx.Value(ctxKeyUser).(store.User)
	return u, ok
}
