package mcproto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"unicode/utf16"
)

// Next-state values carried by the handshake.
const (
	// StateStatus is a server list ping.
	StateStatus int32 = 1
	// StateLogin is an ordinary join.
	StateLogin int32 = 2
	// StateTransfer was added in 1.20.5 for server-to-server transfers. It
	// enters the login state exactly like StateLogin, so it must be handled
	// identically — a proxy that only checks for StateLogin silently loses the
	// player name on transferred connections.
	StateTransfer int32 = 3
)

// Packet ids for the states larxy parses. Ids are only unique within a state,
// which is why nothing here is used without also knowing the state.
const (
	PacketIDHandshake      int32 = 0x00 // handshaking, client -> server
	PacketIDStatusRequest  int32 = 0x00 // status, client -> server
	PacketIDStatusResponse int32 = 0x00 // status, server -> client
	PacketIDPing           int32 = 0x01 // status, client -> server; the pong shares the id
	PacketIDLoginStart     int32 = 0x00 // login, client -> server
	// PacketIDLoginDisconnect shares the id with login start, and is told apart by
	// direction: this one is server -> client.
	PacketIDLoginDisconnect int32 = 0x00 // login, server -> client
)

// Handshake is the first packet of every modern connection.
type Handshake struct {
	ProtocolVersion int32
	ServerAddress   string
	ServerPort      uint16
	NextState       int32
}

// WantsStatus reports whether the connection is a server list ping rather than
// an attempt to join.
func (h Handshake) WantsStatus() bool { return h.NextState == StateStatus }

// WantsLogin reports whether the connection intends to join. Both StateLogin
// and StateTransfer do.
func (h Handshake) WantsLogin() bool {
	return h.NextState == StateLogin || h.NextState == StateTransfer
}

// DecodeHandshake parses a handshake frame.
func DecodeHandshake(f *Frame) (Handshake, error) {
	var h Handshake

	if f.PacketID != PacketIDHandshake {
		return h, fmt.Errorf("%w: got packet id 0x%02X", ErrNotHandshake, f.PacketID)
	}

	r := bytes.NewReader(f.Payload)

	protocolVersion, _, err := ReadVarInt(r)
	if err != nil {
		return h, fmt.Errorf("handshake protocol version: %w", err)
	}

	address, err := ReadString(r)
	if err != nil {
		return h, fmt.Errorf("handshake server address: %w", err)
	}

	var portBytes [2]byte
	if _, err := io.ReadFull(r, portBytes[:]); err != nil {
		return h, fmt.Errorf("handshake server port: %w", err)
	}

	nextState, _, err := ReadVarInt(r)
	if err != nil {
		return h, fmt.Errorf("handshake next state: %w", err)
	}

	h.ProtocolVersion = protocolVersion
	h.ServerAddress = address
	h.ServerPort = binary.BigEndian.Uint16(portBytes[:])
	h.NextState = nextState
	return h, nil
}

// DecodeLoginStart extracts the player's name.
//
// Only the leading String(16) is read. Everything after it varies by protocol
// version — chat signing data in 1.19, an optional UUID from 1.19.3, a mandatory
// one later — and the name is always first. Reading just the name avoids
// committing to a version matrix that would be wrong for some release, while
// still yielding the one fact the panel needs to attribute a connection.
func DecodeLoginStart(f *Frame) (string, error) {
	if f.PacketID != PacketIDLoginStart {
		return "", fmt.Errorf("%w: got packet id 0x%02X", ErrNotLoginStart, f.PacketID)
	}
	name, err := ReadString(bytes.NewReader(f.Payload))
	if err != nil {
		return "", fmt.Errorf("login start name: %w", err)
	}
	return name, nil
}

// StatusVersion is the version object of a status response.
type StatusVersion struct {
	Name     string `json:"name"`
	Protocol int32  `json:"protocol"`
}

// StatusPlayers is the players object of a status response.
type StatusPlayers struct {
	Max    int `json:"max"`
	Online int `json:"online"`
}

// StatusResponse is the document a server returns from a server list ping.
//
// Description is `any` because the protocol permits both a plain string and a
// full chat component object, and third-party servers (Spigot, Paper) send the
// latter. Callers pass whichever they mean; nothing here re-parses a response
// forwarded from a backend.
type StatusResponse struct {
	Version            StatusVersion  `json:"version"`
	Players            *StatusPlayers `json:"players,omitempty"`
	Description        any            `json:"description"`
	Favicon            string         `json:"favicon,omitempty"`
	EnforcesSecureChat bool           `json:"enforcesSecureChat,omitempty"`
}

// TextDescription is the simplest chat component: a bare text object.
func TextDescription(text string) map[string]any {
	return map[string]any{"text": text}
}

// EncodeStatusResponse wraps a status document in a status response frame.
func EncodeStatusResponse(sr StatusResponse) ([]byte, error) {
	doc, err := json.Marshal(sr)
	if err != nil {
		return nil, fmt.Errorf("encode status response: %w", err)
	}
	return EncodeFrame(PacketIDStatusResponse, AppendString(nil, string(doc))), nil
}

// DecodePingPayload validates a ping request and returns its payload.
func DecodePingPayload(f *Frame) ([]byte, error) {
	if f.PacketID != PacketIDPing {
		return nil, fmt.Errorf("mcproto: expected ping 0x01, got 0x%02X", f.PacketID)
	}
	if len(f.Payload) != 8 {
		return nil, fmt.Errorf("mcproto: ping payload must be 8 bytes, got %d", len(f.Payload))
	}
	return f.Payload, nil
}

// EncodePong echoes a ping payload back.
//
// The value must be byte-identical to what the client sent: the client times the
// round trip from it, and the protocol documents it as "should be the same as
// sent by the client".
func EncodePong(payload []byte) []byte {
	return EncodeFrame(PacketIDPing, payload)
}

// LegacyKickResponse builds the 0xFF kick packet sent to a pre-1.7 client.
//
// Two details here are easy to get wrong and both are silent when wrong:
//
//   - The length field counts UTF-16 code units, not bytes.
//   - The protocol field is hardcoded to 127, which is not a real protocol
//     number. 1.7+ servers return it precisely so that ancient clients conclude
//     the server is incompatible instead of trying to join.
func LegacyKickResponse(versionName, motd string, online, maxPlayers int) []byte {
	const maxLegacyUnits = 256

	body := "\u00a71\x00" + "127" + "\x00" + versionName + "\x00" + motd + "\x00" +
		strconv.Itoa(online) + "\x00" + strconv.Itoa(maxPlayers)

	units := utf16.Encode([]rune(body))
	if len(units) > maxLegacyUnits {
		units = units[:maxLegacyUnits]
	}

	out := make([]byte, 0, 3+2*len(units))
	out = append(out, 0xFF)
	out = binary.BigEndian.AppendUint16(out, uint16(len(units)))
	for _, u := range units {
		out = binary.BigEndian.AppendUint16(out, u)
	}
	return out
}
