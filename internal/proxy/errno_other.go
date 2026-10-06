//go:build !windows

package proxy

import (
	"errors"
	"syscall"
)

// isPeerGoneErrno reports whether err is a Unix errno meaning the peer went away
// without a clean shutdown.
//
// A reset or a broken pipe is ordinary: players close the game, laptops sleep,
// and networks drop. None of it is actionable, so it must not be logged as a
// proxy failure.
func isPeerGoneErrno(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNABORTED)
}
