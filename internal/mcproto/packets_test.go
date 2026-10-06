package mcproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestDecodeHandshake(t *testing.T) {
	raw := handshakeBytes(t, 767, "survival.example.com", 25565, StateLogin)

	fr := NewFrameReader(bytes.NewReader(raw))
	frame, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}

	hs, err := DecodeHandshake(frame)
	if err != nil {
		t.Fatalf("DecodeHandshake: %v", err)
	}

	if hs.ProtocolVersion != 767 {
		t.Errorf("ProtocolVersion = %d, want 767", hs.ProtocolVersion)
	}
	if hs.ServerAddress != "survival.example.com" {
		t.Errorf("ServerAddress = %q", hs.ServerAddress)
	}
	if hs.ServerPort != 25565 {
		t.Errorf("ServerPort = %d, want 25565", hs.ServerPort)
	}
	if hs.NextState != StateLogin {
		t.Errorf("NextState = %d, want %d", hs.NextState, StateLogin)
	}
	if !hs.WantsLogin() || hs.WantsStatus() {
		t.Error("state predicates disagree with NextState=login")
	}
}

func TestDecodeHandshakeKeepsForgeToken(t *testing.T) {
	// Forge appends "\0FML3\0" to the address. Decoding must not choke on it, and
	// must not silently drop it either: the raw frame is what gets forwarded, so
	// the backend still sees the token.
	address := "survival.example.com\x00FML3\x00"
	raw := handshakeBytes(t, 767, address, 25565, StateLogin)

	fr := NewFrameReader(bytes.NewReader(raw))
	frame, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}

	hs, err := DecodeHandshake(frame)
	if err != nil {
		t.Fatalf("DecodeHandshake: %v", err)
	}
	if hs.ServerAddress != address {
		t.Errorf("ServerAddress = %q, want %q", hs.ServerAddress, address)
	}
	if !bytes.Equal(frame.Raw, raw) {
		t.Error("the frame carrying a Forge token was not preserved byte for byte")
	}
}

func TestDecodeHandshakeRejectsWrongPacketID(t *testing.T) {
	frame := &Frame{PacketID: 0x01, Payload: nil}
	if _, err := DecodeHandshake(frame); !errors.Is(err, ErrNotHandshake) {
		t.Fatalf("err = %v, want ErrNotHandshake", err)
	}
}

func TestDecodeHandshakeRejectsTruncatedPayload(t *testing.T) {
	// Protocol version and address, then nothing where the port should be.
	payload := AppendVarInt(nil, 767)
	payload = AppendString(payload, "a.example.com")

	if _, err := DecodeHandshake(&Frame{PacketID: PacketIDHandshake, Payload: payload}); err == nil {
		t.Fatal("DecodeHandshake accepted a payload with no port field")
	}
}

func TestHandshakeStatePredicates(t *testing.T) {
	// Transfer (1.20.5+) enters the login state exactly like a normal join, so a
	// proxy that only checks for StateLogin loses the player name on transferred
	// connections.
	transfer := Handshake{NextState: StateTransfer}
	if !transfer.WantsLogin() {
		t.Error("transfer state must be treated as a login")
	}
	if transfer.WantsStatus() {
		t.Error("transfer state is not a status ping")
	}

	status := Handshake{NextState: StateStatus}
	if !status.WantsStatus() || status.WantsLogin() {
		t.Error("status state was misclassified")
	}

	unknown := Handshake{NextState: 99}
	if unknown.WantsStatus() || unknown.WantsLogin() {
		t.Error("an unknown state must satisfy neither predicate")
	}
}

func TestDecodeLoginStartReadsNameBeforeVersionSpecificFields(t *testing.T) {
	// The name is the leading String(16) in every protocol version. Everything
	// after it varies (chat signing data, an optional UUID, then a mandatory
	// one), so decoding must not require knowing the version.
	for _, suffix := range [][]byte{
		nil,
		{0x00},                   // has-signature-data = false
		{0x01, 0x00},             // has-signature-data = true, then junk
		{0x01, 0x00, 0x01, 0x02}, // optional UUID present
	} {
		payload := AppendString(nil, "Notch")
		payload = append(payload, suffix...)

		name, err := DecodeLoginStart(&Frame{PacketID: PacketIDLoginStart, Payload: payload})
		if err != nil {
			t.Fatalf("DecodeLoginStart with suffix % x: %v", suffix, err)
		}
		if name != "Notch" {
			t.Errorf("name = %q, want Notch", name)
		}
	}
}

func TestDecodeLoginStartRejectsWrongPacketID(t *testing.T) {
	if _, err := DecodeLoginStart(&Frame{PacketID: 0x02}); !errors.Is(err, ErrNotLoginStart) {
		t.Fatalf("err = %v, want ErrNotLoginStart", err)
	}
}

func TestLegacyKickResponseLengthCountsUTF16Units(t *testing.T) {
	// Three different numbers are in play for the same body, and only one of them
	// belongs in the length field:
	//
	//   wantUTF8Bytes  what len(body) returns in Go — the number a naive
	//                  implementation writes, and the classic off-by-two here
	//   wantUnits      UTF-16 code units — what the protocol actually wants
	//   on the wire    2 bytes per unit, so 2*wantUnits
	tests := []struct {
		name          string
		version       string
		motd          string
		online        int
		max           int
		wantUnits     int
		wantUTF8Bytes int
	}{
		{
			// All characters are in the BMP, so units and runes agree; "é" still
			// costs two UTF-8 bytes, so the UTF-8 length runs ahead of the units.
			name: "bmp only", version: "larxy", motd: "héllo", online: 1, max: 20,
			wantUnits: 23, wantUTF8Bytes: 25,
		},
		{
			// An emoji outside the BMP is one rune, two UTF-16 units and four
			// UTF-8 bytes: here the UTF-8 length (18) is longer than the wire
			// length (30) but shorter than naive arithmetic would suggest.
			name: "astral plane", version: "v", motd: "🎉", online: 0, max: 1,
			wantUnits: 15, wantUTF8Bytes: 18,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := LegacyKickResponse(tc.version, tc.motd, tc.online, tc.max)

			if out[0] != 0xFF {
				t.Fatalf("first byte = 0x%02X, want 0xFF", out[0])
			}

			gotUnits := int(out[1])<<8 | int(out[2])
			if gotUnits != tc.wantUnits {
				t.Errorf("declared length = %d UTF-16 units, want %d", gotUnits, tc.wantUnits)
			}

			if body := len(out) - 3; body != 2*tc.wantUnits {
				t.Errorf("encoded body = %d bytes, want %d (2 per code unit)", body, 2*tc.wantUnits)
			}

			// The whole point of the case: the UTF-8 byte count is not the number
			// that goes in the length field.
			if tc.wantUTF8Bytes == tc.wantUnits {
				t.Fatalf("test case is not discriminating: UTF-8 length equals unit count (%d)", tc.wantUTF8Bytes)
			}

			// The response must open with the §1 marker and a null, which is what
			// tells a legacy client this is a modern server.
			if got := out[3:7]; !bytes.Equal(got, []byte{0x00, 0xA7, 0x00, 0x31}) {
				t.Errorf("body does not start with the §1 marker: % x", got)
			}
		})
	}
}

func TestEncodeStatusResponseEchoesProtocol(t *testing.T) {
	const clientProtocol = 767

	out, err := EncodeStatusResponse(StatusResponse{
		Version:     StatusVersion{Name: "larxy", Protocol: clientProtocol},
		Description: TextDescription("hello"),
	})
	if err != nil {
		t.Fatalf("EncodeStatusResponse: %v", err)
	}

	fr := NewFrameReader(bytes.NewReader(out))
	frame, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if frame.PacketID != PacketIDStatusResponse {
		t.Fatalf("PacketID = 0x%02X, want 0x00", frame.PacketID)
	}

	doc, err := ReadString(bytes.NewReader(frame.Payload))
	if err != nil {
		t.Fatalf("ReadString: %v", err)
	}

	var decoded struct {
		Version struct {
			Name     string `json:"name"`
			Protocol int32  `json:"protocol"`
		} `json:"version"`
		Description map[string]any `json:"description"`
	}
	if err := json.Unmarshal([]byte(doc), &decoded); err != nil {
		t.Fatalf("status document is not valid JSON: %v (%s)", err, doc)
	}

	// Echoing the client's own protocol number is what keeps the client from
	// marking the entry as version-incompatible and hiding the message.
	if decoded.Version.Protocol != clientProtocol {
		t.Errorf("protocol = %d, want %d", decoded.Version.Protocol, clientProtocol)
	}
	if decoded.Description["text"] != "hello" {
		t.Errorf("description = %v", decoded.Description)
	}
}

func TestDecodePingPayload(t *testing.T) {
	payload := []byte{1, 2, 3, 4, 5, 6, 7, 8}

	got, err := DecodePingPayload(&Frame{PacketID: PacketIDPing, Payload: payload})
	if err != nil {
		t.Fatalf("DecodePingPayload: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Errorf("payload = % x, want % x", got, payload)
	}

	if _, err := DecodePingPayload(&Frame{PacketID: PacketIDPing, Payload: payload[:4]}); err == nil {
		t.Error("a four-byte ping payload was accepted")
	}
	if _, err := DecodePingPayload(&Frame{PacketID: 0x00, Payload: payload}); err == nil {
		t.Error("a non-ping packet was accepted as a ping")
	}
}

func TestEncodePongEchoesPayload(t *testing.T) {
	payload := []byte{9, 8, 7, 6, 5, 4, 3, 2}

	fr := NewFrameReader(bytes.NewReader(EncodePong(payload)))
	frame, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if frame.PacketID != PacketIDPing {
		t.Errorf("PacketID = 0x%02X, want 0x01", frame.PacketID)
	}
	if !bytes.Equal(frame.Payload, payload) {
		t.Errorf("pong payload = % x, want % x", frame.Payload, payload)
	}
}
