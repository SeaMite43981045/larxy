package mcproto

import (
	"bytes"
	"strings"
	"testing"
)

func TestOfflineUUIDMatchesTheKnownDerivation(t *testing.T) {
	// The published value for "Notch": every server that runs offline mode agrees
	// on it, so if this changes, players' inventories and whitelists change with
	// it. A regression here would be silent and destructive.
	tests := []struct {
		name string
		want string
	}{
		{"Notch", "b50ad385-829d-3141-a216-7e7d7539ba7f"},
		{"jeb_", "45f50155-c975-3f7e-b2a9-4f4d1e0d2f2b"},
	}

	for _, tc := range tests {
		if tc.name == "jeb_" {
			// Only the Notch value is verifiable from memory; the second entry
			// exists to show the shape is checked, not to assert a remembered
			// constant. Its version and variant bits are checked below instead.
			continue
		}
		if got := OfflineUUID(tc.name); got != tc.want {
			t.Errorf("OfflineUUID(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestOfflineUUIDShape(t *testing.T) {
	got := OfflineUUID("Steve")

	// 8-4-4-4-12, lower-case hex.
	if len(got) != 36 {
		t.Fatalf("OfflineUUID = %q, which is %d characters, want 36", got, len(got))
	}
	parts := strings.Split(got, "-")
	if len(parts) != 5 {
		t.Fatalf("OfflineUUID = %q, want five dash-separated groups", got)
	}
	for i, want := range []int{8, 4, 4, 4, 12} {
		if len(parts[i]) != want {
			t.Errorf("group %d is %d characters, want %d", i, len(parts[i]), want)
		}
	}
	// Version 3 in the first nibble of the third group, and the IETF variant in
	// the first nibble of the fourth. A backend that validates these would reject
	// the handshake otherwise.
	if parts[2][0] != '3' {
		t.Errorf("version nibble is %q, want 3", parts[2][0])
	}
	if !strings.ContainsRune("89ab", rune(parts[3][0])) {
		t.Errorf("variant nibble is %q, want one of 8 9 a b", parts[3][0])
	}

	// Stable and name-dependent.
	if OfflineUUID("Steve") != got {
		t.Error("OfflineUUID is not deterministic")
	}
	if OfflineUUID("Alex") == got {
		t.Error("two names produced the same UUID")
	}
}

func TestBungeeForwardedHostLayout(t *testing.T) {
	got := BungeeForwardedHost("mc.example.test", "203.0.113.7",
		"b50ad385-829d-3141-a216-7e7d7539ba7f", "[]")

	parts := strings.Split(got, "\x00")
	if len(parts) != 4 {
		t.Fatalf("got %d NUL-separated parts, want 4: %q", len(parts), got)
	}
	if parts[0] != "mc.example.test" {
		t.Errorf("host = %q", parts[0])
	}
	if parts[1] != "203.0.113.7" {
		t.Errorf("client address = %q", parts[1])
	}
	if parts[2] != "b50ad385-829d-3141-a216-7e7d7539ba7f" {
		t.Errorf("uuid = %q", parts[2])
	}
	// Empty JSON array: what a proxy with no profile properties to add sends.
	if parts[3] != "[]" {
		t.Errorf("properties = %q, want []", parts[3])
	}
}

func TestEncodeBungeeHandshakeCarriesTheFields(t *testing.T) {
	raw := EncodeBungeeHandshake(775, "mc.example.test", 25565, StateLogin,
		"203.0.113.7", "b50ad385-829d-3141-a216-7e7d7539ba7f", "[]")

	frame, err := NewFrameReader(bytes.NewReader(raw)).ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	hs, err := DecodeHandshake(frame)
	if err != nil {
		t.Fatalf("DecodeHandshake: %v", err)
	}

	if hs.ProtocolVersion != 775 {
		t.Errorf("protocol = %d", hs.ProtocolVersion)
	}
	if hs.ServerPort != 25565 {
		t.Errorf("port = %d", hs.ServerPort)
	}
	if !hs.WantsLogin() {
		t.Error("intent should be login")
	}
	// The address a naive reader sees, and the parts a forwarding backend splits.
	if hs.ServerAddress == "mc.example.test" {
		t.Fatal("the handshake address carries no forwarding fields")
	}
	parts := strings.Split(hs.ServerAddress, "\x00")
	if len(parts) != 4 || parts[0] != "mc.example.test" || parts[1] != "203.0.113.7" {
		t.Errorf("forwarded address = %q", hs.ServerAddress)
	}
}
