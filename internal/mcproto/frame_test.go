package mcproto

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// handshakeBytes builds a handshake frame for tests. The width of the length
// prefix is computed rather than assumed, which is the whole point.
func handshakeBytes(t *testing.T, protocol int32, address string, port uint16, nextState int32) []byte {
	t.Helper()

	payload := AppendVarInt(nil, protocol)
	payload = AppendString(payload, address)
	payload = append(payload, byte(port>>8), byte(port))
	payload = AppendVarInt(payload, nextState)

	return EncodeFrame(PacketIDHandshake, payload)
}

func TestReadFramePreservesRawBytes(t *testing.T) {
	raw := handshakeBytes(t, 767, "survival.example.com", 25565, StateLogin)

	fr := NewFrameReader(bytes.NewReader(raw))
	frame, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}

	// Raw must be byte-identical to the input: the proxy forwards it verbatim
	// instead of re-encoding, so any difference is data loss.
	if !bytes.Equal(frame.Raw, raw) {
		t.Errorf("Raw = % x, want % x", frame.Raw, raw)
	}
	if frame.PacketID != PacketIDHandshake {
		t.Errorf("PacketID = 0x%02X, want 0x00", frame.PacketID)
	}
}

func TestReadFrameHandlesByteAtATimeDelivery(t *testing.T) {
	raw := handshakeBytes(t, 767, "a.example.com", 25565, StateStatus)

	// TCP may deliver a frame in arbitrary pieces; one byte at a time is the
	// worst case and must work.
	fr := NewFrameReader(iotest.OneByteReader(bytes.NewReader(raw)))
	frame, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame over a one-byte reader: %v", err)
	}
	if !bytes.Equal(frame.Raw, raw) {
		t.Errorf("Raw = % x, want % x", frame.Raw, raw)
	}
	if len(frame.Payload) == 0 {
		t.Error("Payload is empty")
	}
}

func TestReadFrameDoesNotAssumeOneByteLengthPrefix(t *testing.T) {
	// A frame longer than 127 bytes has a two-byte length prefix. Code that
	// hardcodes one byte here reads the wrong body and desynchronises, which is
	// exactly how mc-router mis-parsed status responses for long hostnames.
	if got := VarIntLen(200); got != 2 {
		t.Fatalf("precondition failed: VarIntLen(200) = %d, want 2", got)
	}

	longAddress := strings.Repeat("a", 200) + ".example.com"
	raw := handshakeBytes(t, 767, longAddress, 25565, StateStatus)

	fr := NewFrameReader(bytes.NewReader(raw))
	frame, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}

	hs, err := DecodeHandshake(frame)
	if err != nil {
		t.Fatalf("DecodeHandshake: %v", err)
	}
	if hs.ServerAddress != longAddress {
		t.Errorf("ServerAddress = %q, want %q", hs.ServerAddress, longAddress)
	}
	if !bytes.Equal(frame.Raw, raw) {
		t.Error("Raw does not match the input for a two-byte length prefix")
	}
}

// eofAfterFirstByte yields one byte and then reports EOF forever, modelling a
// client that declares a packet length and then disappears.
type eofAfterFirstByte struct {
	first byte
	sent  bool
}

func (r *eofAfterFirstByte) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		p[0] = r.first
		return 1, nil
	}
	return 0, io.EOF
}

func TestReadFrameReturnsPromptlyOnTruncatedFrame(t *testing.T) {
	// This is the failure mode that took mc-router down: its frame reader
	// swallowed io.EOF, so a half-sent packet made the read loop spin at 10 Hz
	// forever, leaking a goroutine and a socket per scan. A truncated frame must
	// surface as an error immediately.
	reader := &eofAfterFirstByte{first: 0x05} // declares five more bytes, sends none
	fr := NewFrameReader(reader)

	// No timeout: if the implementation spins, this test hangs and the runner
	// reports it, which is the correct signal.
	frame, err := fr.ReadFrame()
	if err == nil {
		t.Fatalf("ReadFrame returned a frame (%+v) for a truncated stream", frame)
	}
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want io.EOF or io.ErrUnexpectedEOF", err)
	}

	// The bytes that did arrive must remain available for forwarding.
	if got := fr.Pending(); len(got) != 1 || got[0] != 0x05 {
		t.Errorf("Pending() = % x, want 05", got)
	}
}

func TestReadFramePendingHoldsPartialBody(t *testing.T) {
	// Length prefix plus two body bytes, then the stream ends.
	stream := []byte{0x05, 0xAA, 0xBB}
	fr := NewFrameReader(bytes.NewReader(stream))

	if _, err := fr.ReadFrame(); err == nil {
		t.Fatal("ReadFrame succeeded on a truncated frame")
	}
	if got := fr.Pending(); !bytes.Equal(got, stream) {
		t.Errorf("Pending() = % x, want % x", got, stream)
	}
}

func TestReadFrameRejectsOversizedLength(t *testing.T) {
	// Declare a frame larger than the protocol maximum. The reader must refuse
	// before allocating, otherwise a four-byte prefix is a memory-amplification
	// attack.
	stream := AppendVarInt(nil, MaxFrameLength+1)
	fr := NewFrameReader(bytes.NewReader(stream))

	_, err := fr.ReadFrame()
	if !errors.Is(err, ErrFrameTooBig) {
		t.Fatalf("err = %v, want ErrFrameTooBig", err)
	}
}

func TestReadFrameRejectsNegativeLength(t *testing.T) {
	stream := AppendVarInt(nil, -1)
	fr := NewFrameReader(bytes.NewReader(stream))

	if _, err := fr.ReadFrame(); !errors.Is(err, ErrNegativeLength) {
		t.Fatalf("err = %v, want ErrNegativeLength", err)
	}
}

func TestReadFrameDoesNotReuseRawBuffer(t *testing.T) {
	// Two frames read back to back must not share a backing array: the caller
	// keeps the first frame's Raw to forward it, and the second read would
	// overwrite those bytes.
	first := handshakeBytes(t, 767, "one.example.com", 25565, StateStatus)
	second := EncodeFrame(PacketIDStatusRequest, nil)
	stream := append(append([]byte{}, first...), second...)

	fr := NewFrameReader(bytes.NewReader(stream))

	frame1, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("first ReadFrame: %v", err)
	}
	frame2, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("second ReadFrame: %v", err)
	}

	if !bytes.Equal(frame1.Raw, first) {
		t.Errorf("first frame Raw was mutated by the second read: % x, want % x", frame1.Raw, first)
	}
	if !bytes.Equal(frame2.Raw, second) {
		t.Errorf("second frame Raw = % x, want % x", frame2.Raw, second)
	}
}

func TestReadFrameContinuesAfterFirstFrame(t *testing.T) {
	// The status request typically arrives in the same TCP segment as the
	// handshake, so it is already sitting in the buffered reader. Reading it must
	// work without touching the socket again.
	stream := append(
		handshakeBytes(t, 767, "a.example.com", 25565, StateStatus),
		EncodeFrame(PacketIDStatusRequest, nil)...,
	)

	fr := NewFrameReader(bytes.NewReader(stream))

	if _, err := fr.ReadFrame(); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	second, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("status request: %v", err)
	}
	if second.PacketID != PacketIDStatusRequest {
		t.Errorf("PacketID = 0x%02X, want 0x00", second.PacketID)
	}
	if len(second.Payload) != 0 {
		t.Errorf("status request payload = % x, want empty", second.Payload)
	}
}

func TestIsLegacyPing(t *testing.T) {
	if !IsLegacyPing(0xFE) {
		t.Error("0xFE must be recognised as a legacy ping")
	}
	// A handshake frame is far shorter than 127 bytes, so its length prefix can
	// never be 0xFE — the two cases are unambiguous.
	if IsLegacyPing(0x10) {
		t.Error("a typical handshake length byte was misread as a legacy ping")
	}
}
