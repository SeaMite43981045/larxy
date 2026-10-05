package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// SessionCookieName is the panel session cookie.
const SessionCookieName = "larxy_session"

// sessionTokenBytes is the entropy of a session token. 32 bytes (256 bits)
// makes guessing infeasible; the token is opaque, carrying no claims.
const sessionTokenBytes = 32

// NewSessionToken returns a fresh random token for the client cookie along with
// the hash to persist. Only the hash is ever stored, so a database leak does
// not yield usable sessions.
func NewSessionToken() (token, tokenHash string, err error) {
	buf := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate session token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(buf)
	return token, HashSessionToken(token), nil
}

// HashSessionToken maps a cookie value to its stored lookup key.
//
// SHA-256 without a salt is correct here (unlike for passwords): the input is
// already 256 bits of uniform randomness, so there is nothing to brute-force and
// lookups must stay deterministic.
func HashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
