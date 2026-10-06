//go:build windows

package proxy

import (
	"errors"
	"syscall"
)

// isPeerGoneErrno reports whether err is Windows' way of saying the peer went
// away without a clean shutdown.
//
// syscall.ECONNRESET does exist on Windows, but it is an invented value from
// Go's "support what package os and others expect" block rather than the real
// socket error. A reset connection carries WSAECONNRESET (10054), so matching
// only ECONNRESET silently fails here — and the consequence is not cosmetic:
// every player who closes the game abruptly would be logged as a proxy error,
// burying the failures that matter.
func isPeerGoneErrno(err error) bool {
	return errors.Is(err, syscall.WSAECONNRESET) ||
		errors.Is(err, syscall.WSAECONNABORTED) ||
		errors.Is(err, syscall.ERROR_NETNAME_DELETED) ||
		// Kept for the cases where the invented constant does surface.
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE)
}
