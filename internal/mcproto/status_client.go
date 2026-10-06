package mcproto

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Client-side status helpers.
//
// The proxy needs to speak just enough of the protocol to ask a backend how it
// is — the same exchange a player's server list performs. Keeping it here means
// the health checker does not grow its own copy of the framing rules.

// EncodeHandshake builds a handshake frame.
//
// A protocol version of -1 is the documented convention for "I am only asking",
// and real servers accept it, which matters because the health checker must not
// have to know which Minecraft version a backend runs.
func EncodeHandshake(protocolVersion int32, address string, port uint16, nextState int32) []byte {
	payload := AppendVarInt(nil, protocolVersion)
	payload = AppendString(payload, address)
	payload = append(payload, byte(port>>8), byte(port))
	payload = AppendVarInt(payload, nextState)
	return EncodeFrame(PacketIDHandshake, payload)
}

// EncodeStatusRequest builds the empty status request frame.
func EncodeStatusRequest() []byte {
	return EncodeFrame(PacketIDStatusRequest, nil)
}

// DecodeStatusResponse parses a status response into its document.
func DecodeStatusResponse(f *Frame) (StatusResponse, error) {
	var sr StatusResponse

	if f.PacketID != PacketIDStatusResponse {
		// In the status state both directions use 0x00, so this only fires when
		// the peer is not speaking the status protocol at all.
		return sr, fmt.Errorf("mcproto: expected status response 0x00, got 0x%02X", f.PacketID)
	}

	doc, err := ReadString(bytes.NewReader(f.Payload))
	if err != nil {
		return sr, fmt.Errorf("status response document: %w", err)
	}
	if err := json.Unmarshal([]byte(doc), &sr); err != nil {
		return sr, fmt.Errorf("status response document is not valid JSON: %w", err)
	}
	return sr, nil
}

// MOTDText flattens a status description to plain text.
//
// The protocol permits a bare string or a chat component, and third-party servers
// send the latter. A checker that only handled strings would report an empty MOTD
// for exactly the servers people care most about, so both shapes — and the
// nested "extra" array that carries multi-colour MOTDs — are handled.
func MOTDText(description any) string {
	switch d := description.(type) {
	case nil:
		return ""
	case string:
		return d
	case map[string]any:
		var buf bytes.Buffer
		if text, ok := d["text"].(string); ok {
			buf.WriteString(text)
		}
		if extra, ok := d["extra"].([]any); ok {
			for _, part := range extra {
				buf.WriteString(MOTDText(part))
			}
		}
		return buf.String()
	case []any:
		var buf bytes.Buffer
		for _, part := range d {
			buf.WriteString(MOTDText(part))
		}
		return buf.String()
	default:
		return ""
	}
}
