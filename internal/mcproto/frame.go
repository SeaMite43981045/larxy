package mcproto

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
)

// Frame is one decoded packet together with the exact bytes it occupied on the
// wire, so that a caller can forward it verbatim rather than re-encode it.
//
// Re-encoding is what makes transparent proxies fragile: any field the proxy
// does not understand would be dropped. Forwarding Raw preserves everything,
// including Forge's extra handshake data and any padding a mod adds.
type Frame struct {
	// PacketID is the leading VarInt of the frame body.
	PacketID int32
	// Payload is everything after the packet id.
	Payload []byte
	// Raw is the complete on-wire encoding, length prefix included.
	Raw []byte
}

// FrameReader reads protocol frames from a buffered stream.
//
// It records the bytes consumed for the frame currently in progress. If a read
// fails partway through — a timeout, a half-sent packet followed by a FIN, a
// malformed VarInt — Pending returns those bytes so the caller can still forward
// them. Dropping them would silently corrupt the stream, which is the failure
// mode that makes a proxy lose a player mid-join with no useful error anywhere.
//
// Compressed framing is deliberately not implemented. Compression is negotiated
// by the server during login, after the client has already sent its handshake
// and login start, and the status exchange never enables it — so the parse
// surface never reaches a compressed client packet. If parsing is ever extended
// beyond the login start, compressed framing must be added here first.
type FrameReader struct {
	br      *bufio.Reader
	pending []byte
}

// NewFrameReader wraps r. The bufio.Reader is created here rather than accepted
// so that the frame reader is the only thing reading the connection; sharing a
// reader with a later byte copy is how buffered bytes get lost.
func NewFrameReader(r io.Reader) *FrameReader {
	return &FrameReader{br: bufio.NewReaderSize(r, 4096)}
}

// Buffered exposes the underlying reader so that, once parsing stops, a plain
// byte copy can continue from the same position — draining whatever the buffered
// reader already holds instead of skipping it.
func (fr *FrameReader) Buffered() *bufio.Reader { return fr.br }

// Pending returns the bytes consumed for a frame that failed to complete. The
// caller must forward them before switching to a byte copy.
func (fr *FrameReader) Pending() []byte { return fr.pending }

// ReadFrame reads one frame.
func (fr *FrameReader) ReadFrame() (*Frame, error) {
	// Start a fresh buffer: the bytes of a completed frame are handed to the
	// caller, so reusing the slice would let the next read overwrite them.
	fr.pending = nil

	length, err := fr.readVarInt()
	if err != nil {
		return nil, err
	}
	if length < 0 {
		return nil, ErrNegativeLength
	}
	if length > MaxFrameLength {
		return nil, fmt.Errorf("%w: %d", ErrFrameTooBig, length)
	}

	body := make([]byte, length)
	if err := fr.readFull(body); err != nil {
		return nil, err
	}

	raw := fr.pending
	fr.pending = nil

	// The packet id is itself a VarInt inside the frame body.
	id, width, err := ReadVarInt(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("mcproto: frame body has no readable packet id: %w", err)
	}

	return &Frame{PacketID: id, Payload: body[width:], Raw: raw}, nil
}

// readByte reads one byte, recording it for possible replay.
func (fr *FrameReader) readByte() (byte, error) {
	b, err := fr.br.ReadByte()
	if err != nil {
		return 0, err
	}
	fr.pending = append(fr.pending, b)
	return b, nil
}

// readVarInt is ReadVarInt through the recording path.
func (fr *FrameReader) readVarInt() (int32, error) {
	var (
		acc   uint32
		shift uint
		width int
	)
	for {
		b, err := fr.readByte()
		if err != nil {
			return 0, err
		}
		width++
		acc |= uint32(b&0x7F) << shift
		if b&0x80 == 0 {
			return int32(acc), nil
		}
		if width >= MaxVarIntBytes {
			return 0, ErrVarIntTooBig
		}
		shift += 7
	}
}

// readFull reads len(dst) bytes, recording however many arrived even when the
// read fails, so a partial frame is never lost.
func (fr *FrameReader) readFull(dst []byte) error {
	n, err := io.ReadFull(fr.br, dst)
	if n > 0 {
		fr.pending = append(fr.pending, dst[:n]...)
	}
	return err
}

// EncodeFrame builds an uncompressed frame around a packet id and payload.
func EncodeFrame(packetID int32, payload []byte) []byte {
	body := AppendVarInt(make([]byte, 0, len(payload)+5), packetID)
	body = append(body, payload...)
	out := AppendVarInt(make([]byte, 0, len(body)+5), int32(len(body)))
	return append(out, body...)
}

// IsLegacyPing reports whether a connection opens with the pre-1.7 server list
// ping.
//
// The test is unmistakable: a modern frame starts with a VarInt length, and a
// handshake frame is far shorter than 127 bytes, so a first byte of 0xFE — which
// as a VarInt would mean a multi-byte length — can never begin a valid modern
// frame.
func IsLegacyPing(firstByte byte) bool { return firstByte == 0xFE }

var (
	// ErrNotHandshake means the first frame was not a handshake packet.
	ErrNotHandshake = errors.New("mcproto: first frame is not a handshake packet")
	// ErrNotLoginStart means the second frame of a login was not login start.
	ErrNotLoginStart = errors.New("mcproto: frame is not a login start packet")
)
