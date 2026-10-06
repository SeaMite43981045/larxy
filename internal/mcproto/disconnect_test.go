package mcproto

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestLoginDisconnectCarriesAJSONTextComponent(t *testing.T) {
	const reason = "This server is under maintenance"

	frame, err := NewFrameReader(bytes.NewReader(EncodeLoginDisconnect(reason))).ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	// The login state's disconnect shares packet id 0x00 with login start; they
	// are told apart by direction.
	if frame.PacketID != 0x00 {
		t.Errorf("packet id = 0x%02X, want 0x00", frame.PacketID)
	}

	// The payload is a length-prefixed string, and the string is a JSON document.
	payload, err := ReadString(bytes.NewReader(frame.Payload))
	if err != nil {
		t.Fatalf("the reason is not a string field: %v", err)
	}
	if len(frame.Payload) == 0 {
		t.Fatal("empty payload")
	}
	// The first byte has to be the string's length, not an NBT compound tag (0x0a).
	// Getting this wrong is what made a client report a length where it expected a
	// tag.
	if frame.Payload[0] == 0x0a {
		t.Error("the reason starts with an NBT compound tag")
	}

	var doc map[string]string
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		t.Fatalf("the reason is not valid JSON: %v (%q)", err, payload)
	}
	if doc["text"] != reason {
		t.Errorf("reason = %q, want %q", doc["text"], reason)
	}
}

func TestLoginDisconnectIsTheSameForEveryVersion(t *testing.T) {
	// The encoding does not depend on the client's version, which is the point of
	// the comment on EncodeLoginDisconnect. Nothing in the signature can vary by
	// version, and this pins the output so a future "fix" reintroducing a version
	// switch has to argue with a test.
	first := EncodeLoginDisconnect("same")
	second := EncodeLoginDisconnect("same")
	if !bytes.Equal(first, second) {
		t.Error("the encoding is not deterministic")
	}
	if bytes.Equal(first, EncodeLoginDisconnect("different")) {
		t.Error("the reason is not carried")
	}
}

func TestLoginDisconnectHandlesNonASCII(t *testing.T) {
	// The string length counts bytes, not characters.
	const reason = "本服务器正在维护中"

	frame, err := NewFrameReader(bytes.NewReader(EncodeLoginDisconnect(reason))).ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	payload, err := ReadString(bytes.NewReader(frame.Payload))
	if err != nil {
		t.Fatalf("ReadString: %v", err)
	}
	var doc map[string]string
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["text"] != reason {
		t.Errorf("reason = %q, want %q", doc["text"], reason)
	}
}

func TestLoginDisconnectEscapesItsText(t *testing.T) {
	// A reason with quotes and newlines has to survive as valid JSON rather than
	// producing a document the client rejects.
	reason := "line one\nline \"two\"\ttabbed"

	frame, err := NewFrameReader(bytes.NewReader(EncodeLoginDisconnect(reason))).ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	payload, err := ReadString(bytes.NewReader(frame.Payload))
	if err != nil {
		t.Fatalf("ReadString: %v", err)
	}
	var doc map[string]string
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		t.Fatalf("unmarshal: %v (%q)", err, payload)
	}
	if doc["text"] != reason {
		t.Errorf("reason = %q, want %q", doc["text"], reason)
	}
	if strings.Contains(payload, "\n") {
		t.Error("a raw newline survived into the JSON document")
	}
}
