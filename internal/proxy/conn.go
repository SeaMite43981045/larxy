package proxy

import (
	"errors"
	"io"
	"net"
	"os"
)

// clientIP returns the peer address without its port.
func clientIP(c net.Conn) string {
	if c == nil || c.RemoteAddr() == nil {
		return ""
	}
	if host, _, err := net.SplitHostPort(c.RemoteAddr().String()); err == nil {
		return host
	}
	return c.RemoteAddr().String()
}

// writeAll writes the whole buffer.
//
// io.Writer permits a short write with a nil error, and a half-written frame
// would desynchronise the backend's parser into reading garbage, so the loop is
// not optional.
func writeAll(w io.Writer, b []byte) (int64, error) {
	var total int
	for total < len(b) {
		n, err := w.Write(b[total:])
		total += n
		if err != nil {
			return int64(total), err
		}
		if n == 0 {
			return int64(total), io.ErrShortWrite
		}
	}
	return int64(total), nil
}

// halfCloseWrite shuts down only the write side, so the peer sees end-of-stream
// while the opposite direction can still deliver data.
//
// mc-router never does this: whichever direction finishes first tears the whole
// connection down. That truncates a half-closed exchange — precisely what
// happens when a client disconnects cleanly while the server is still flushing
// its goodbye.
func halfCloseWrite(c net.Conn) {
	type closeWriter interface{ CloseWrite() error }
	if cw, ok := c.(closeWriter); ok {
		_ = cw.CloseWrite()
	}
}

// isNormalClose reports whether an error is the ordinary end of a connection
// rather than a fault worth a warning.
//
// Timeouts count as normal here because they can only occur during the plaintext
// phase, where a client that sends a handshake and then nothing is expected
// behaviour (and exactly what larxy's own status handling does).
func isNormalClose(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	// Platform-specific: see errno_windows.go for why this cannot be a direct
	// comparison against syscall.ECONNRESET.
	return isPeerGoneErrno(err)
}
