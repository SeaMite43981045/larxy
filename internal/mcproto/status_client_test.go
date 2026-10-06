package mcproto

import (
	"bytes"
	"strings"
	"testing"
)

func TestEncodeHandshakeRoundTrips(t *testing.T) {
	// A health probe sends -1 because it does not know the backend's version, so
	// round-tripping that value is the case that matters.
	raw := EncodeHandshake(-1, "paper-1", 25566, StateStatus)

	frame, err := NewFrameReader(bytes.NewReader(raw)).ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	hs, err := DecodeHandshake(frame)
	if err != nil {
		t.Fatalf("DecodeHandshake: %v", err)
	}
	if hs.ProtocolVersion != -1 {
		t.Errorf("ProtocolVersion = %d, want -1", hs.ProtocolVersion)
	}
	if hs.ServerAddress != "paper-1" {
		t.Errorf("ServerAddress = %q", hs.ServerAddress)
	}
	if hs.ServerPort != 25566 {
		t.Errorf("ServerPort = %d, want 25566", hs.ServerPort)
	}
	if !hs.WantsStatus() {
		t.Error("NextState should be status")
	}
}

func TestEncodeStatusRequest(t *testing.T) {
	frame, err := NewFrameReader(bytes.NewReader(EncodeStatusRequest())).ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if frame.PacketID != PacketIDStatusRequest {
		t.Errorf("PacketID = 0x%02X, want 0x00", frame.PacketID)
	}
	if len(frame.Payload) != 0 {
		t.Errorf("status request payload = % x, want empty", frame.Payload)
	}
}

func TestStatusResponseRoundTrips(t *testing.T) {
	online, max := 3, 20

	encoded, err := EncodeStatusResponse(StatusResponse{
		Version:     StatusVersion{Name: "Paper 26.1.2", Protocol: 775},
		Players:     &StatusPlayers{Online: online, Max: max},
		Description: TextDescription("larxy test backend"),
	})
	if err != nil {
		t.Fatalf("EncodeStatusResponse: %v", err)
	}

	frame, err := NewFrameReader(bytes.NewReader(encoded)).ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	doc, err := DecodeStatusResponse(frame)
	if err != nil {
		t.Fatalf("DecodeStatusResponse: %v", err)
	}

	if doc.Version.Name != "Paper 26.1.2" || doc.Version.Protocol != 775 {
		t.Errorf("version = %+v", doc.Version)
	}
	if doc.Players == nil || doc.Players.Online != online || doc.Players.Max != max {
		t.Errorf("players = %+v", doc.Players)
	}
	if got := MOTDText(doc.Description); got != "larxy test backend" {
		t.Errorf("MOTDText = %q", got)
	}
}

func TestDecodeStatusResponseRejectsGarbage(t *testing.T) {
	// Wrong packet id: the peer is not speaking the status protocol.
	if _, err := DecodeStatusResponse(&Frame{PacketID: 0x01, Payload: nil}); err == nil {
		t.Error("accepted a non-status packet")
	}

	// Right id, but the document is not JSON. A backend behind a broken plugin or
	// a captive portal can do this, and it must surface as an error rather than a
	// zero-valued healthy result.
	payload := AppendString(nil, "<html>not minecraft</html>")
	if _, err := DecodeStatusResponse(&Frame{PacketID: PacketIDStatusResponse, Payload: payload}); err == nil {
		t.Error("accepted a non-JSON status document")
	}
}

func TestMOTDTextHandlesEveryDescriptionShape(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want string
	}{
		{"missing", nil, ""},
		{"bare string", "hello", "hello"},
		{"text component", map[string]any{"text": "Hello, world!"}, "Hello, world!"},
		{
			// Spigot and Paper send multi-colour MOTDs as a component with nested
			// extras; ignoring "extra" would report only the first fragment.
			name: "component with extras",
			in: map[string]any{
				"text": "A ",
				"extra": []any{
					map[string]any{"text": "Minecraft "},
					map[string]any{"text": "Server"},
				},
			},
			want: "A Minecraft Server",
		},
		{
			name: "array of components",
			in:   []any{map[string]any{"text": "one "}, map[string]any{"text": "two"}},
			want: "one two",
		},
		{"wrong type", 42, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := MOTDText(tc.in); got != tc.want {
				t.Errorf("MOTDText(%v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestMOTDTextHandlesRawJSONShape(t *testing.T) {
	// The realistic path: a status document decoded by encoding/json, where the
	// description arrives as map[string]any with nested values.
	encoded, err := EncodeStatusResponse(StatusResponse{
		Version: StatusVersion{Name: "x", Protocol: 1},
		Description: map[string]any{
			"text":  "",
			"extra": []any{map[string]any{"text": "larxy M1 test backend"}},
		},
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	frame, _ := NewFrameReader(bytes.NewReader(encoded)).ReadFrame()
	doc, err := DecodeStatusResponse(frame)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := MOTDText(doc.Description); !strings.Contains(got, "larxy M1 test backend") {
		t.Errorf("MOTDText = %q, want it to contain the backend MOTD", got)
	}
}
