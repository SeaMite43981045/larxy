// Package mcproto implements exactly as much of the Minecraft Java Edition wire
// protocol as a transparent reverse proxy needs, and no more.
//
// The guiding constraint is that larxy must never become part of the encrypted
// session. It reads the plaintext prefix of a connection (the handshake, the
// player's name, and the status ping), and everything after that is forwarded as
// opaque bytes. There is therefore no packet-id table for the play state, no
// version matrix beyond what the name requires, and no ability to inspect game
// traffic — by design.
package mcproto

import (
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// Protocol limits, enforced before any allocation so that a hostile length
// prefix cannot make the process allocate an arbitrary amount of memory.
const (
	// MaxVarIntBytes is the protocol's hard limit on a VarInt's width.
	MaxVarIntBytes = 5
	// MaxFrameLength is 2^21-1, the largest packet the protocol permits.
	MaxFrameLength = 1<<21 - 1
	// MaxStringLength bounds a length-prefixed string's payload in bytes. The
	// handshake address is String(255), but this is the general ceiling used for
	// defensive decoding.
	MaxStringLength = 32767
)

var (
	// ErrVarIntTooBig means a VarInt had its continuation bit set on the fifth
	// and final permitted byte.
	ErrVarIntTooBig = errors.New("mcproto: VarInt is longer than 5 bytes")
	// ErrFrameTooBig means a declared frame length exceeded MaxFrameLength.
	ErrFrameTooBig = errors.New("mcproto: frame length exceeds 2^21-1")
	// ErrNegativeLength means a length field was negative.
	ErrNegativeLength = errors.New("mcproto: negative length")
	// ErrInvalidUTF8 means a string field was not valid UTF-8. Real clients and
	// mods do occasionally send junk here; the proxy must not treat it as fatal
	// to the process, only to the parse.
	ErrInvalidUTF8 = errors.New("mcproto: string field is not valid UTF-8")
)

// ReadVarInt reads a VarInt and reports how many bytes it occupied.
//
// The width matters in its own right: callers that rewrite a packet need to know
// how many bytes the length prefix took, and assuming it is always one is a real
// bug that only shows up for long hostnames and Forge handshakes.
//
// Note that the encoding is plain LEB128 over a signed int32, not ZigZag: -1 is
// five bytes (FF FF FF FF 0F), and over-long encodings such as 81 00 are legal.
func ReadVarInt(r io.ByteReader) (value int32, width int, err error) {
	var (
		acc   uint32
		shift uint
	)
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, width, err
		}
		width++
		acc |= uint32(b&0x7F) << shift
		if b&0x80 == 0 {
			return int32(acc), width, nil
		}
		if width >= MaxVarIntBytes {
			return 0, width, ErrVarIntTooBig
		}
		shift += 7
	}
}

// VarIntLen reports how many bytes the encoding of v occupies.
func VarIntLen(v int32) int {
	n := 1
	for uv := uint32(v); uv >= 0x80; uv >>= 7 {
		n++
	}
	return n
}

// AppendVarInt appends the encoding of v to dst.
func AppendVarInt(dst []byte, v int32) []byte {
	for uv := uint32(v); ; {
		if uv&^0x7F == 0 {
			return append(dst, byte(uv))
		}
		dst = append(dst, byte(uv&0x7F)|0x80)
		uv >>= 7
	}
}

// ReadString reads a VarInt-length-prefixed UTF-8 string.
func ReadString(r bytesReader) (string, error) {
	n, _, err := ReadVarInt(r)
	if err != nil {
		return "", err
	}
	if n < 0 {
		return "", ErrNegativeLength
	}
	if n > MaxStringLength {
		return "", fmt.Errorf("mcproto: string length %d exceeds %d", n, MaxStringLength)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	if !utf8.Valid(buf) {
		return "", ErrInvalidUTF8
	}
	return string(buf), nil
}

// AppendString appends a VarInt-length-prefixed string to dst.
func AppendString(dst []byte, s string) []byte {
	dst = AppendVarInt(dst, int32(len(s)))
	return append(dst, s...)
}

// bytesReader is the minimal interface ReadString needs. Keeping it narrow makes
// the function usable over a bytes.Reader, a slice cursor, or a test double.
type bytesReader interface {
	io.Reader
	io.ByteReader
}
