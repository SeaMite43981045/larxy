package mcproto

import (
	"bytes"
	"net"
	"testing"
)

func TestEncodeProxyV2HeaderIPv4(t *testing.T) {
	header, err := EncodeProxyV2Header(
		&net.TCPAddr{IP: net.ParseIP("203.0.113.7"), Port: 51234},
		&net.TCPAddr{IP: net.ParseIP("192.168.1.10"), Port: 25565},
	)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	// 16 bytes of header plus 12 of addresses: 4 + 4 + 2 + 2.
	if len(header) != 28 {
		t.Fatalf("header is %d bytes, want 28", len(header))
	}
	if string(header[:12]) != proxyV2Signature {
		t.Errorf("signature = %q", header[:12])
	}
	if header[12] != 0x21 {
		t.Errorf("version/command = 0x%02X, want 0x21 (v2 PROXY)", header[12])
	}
	if header[13] != 0x11 {
		t.Errorf("family = 0x%02X, want 0x11 (IPv4 STREAM)", header[13])
	}
	// The length field counts only the addresses that follow it.
	if got := int(header[14])<<8 | int(header[15]); got != 12 {
		t.Errorf("address length = %d, want 12", got)
	}
	if !bytes.Equal(header[16:20], net.ParseIP("203.0.113.7").To4()) {
		t.Errorf("source address = %v", header[16:20])
	}
	if !bytes.Equal(header[20:24], net.ParseIP("192.168.1.10").To4()) {
		t.Errorf("destination address = %v", header[20:24])
	}
	if got := int(header[24])<<8 | int(header[25]); got != 51234 {
		t.Errorf("source port = %d, want 51234", got)
	}
	if got := int(header[26])<<8 | int(header[27]); got != 25565 {
		t.Errorf("destination port = %d, want 25565", got)
	}
}

func TestEncodeProxyV2HeaderIPv6(t *testing.T) {
	header, err := EncodeProxyV2Header(
		&net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 40000},
		&net.TCPAddr{IP: net.ParseIP("2001:db8::2"), Port: 25565},
	)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	// 16 + (16 + 16 + 2 + 2)
	if len(header) != 52 {
		t.Fatalf("header is %d bytes, want 52", len(header))
	}
	if header[13] != 0x21 {
		t.Errorf("family = 0x%02X, want 0x21 (IPv6 STREAM)", header[13])
	}
	if got := int(header[14])<<8 | int(header[15]); got != 36 {
		t.Errorf("address length = %d, want 36", got)
	}
}

func TestEncodeProxyV2HeaderWidensAMixedPair(t *testing.T) {
	// An IPv4 client reaching an IPv6 listener. The specification requires the
	// IPv4 side to be sent in its IPv4-mapped form rather than guessing a family.
	header, err := EncodeProxyV2Header(
		&net.TCPAddr{IP: net.ParseIP("203.0.113.7"), Port: 51234},
		&net.TCPAddr{IP: net.ParseIP("2001:db8::2"), Port: 25565},
	)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if header[13] != 0x21 {
		t.Errorf("family = 0x%02X, want IPv6 when the pair is mixed", header[13])
	}
	if len(header) != 52 {
		t.Fatalf("header is %d bytes, want 52", len(header))
	}

	want := net.ParseIP("203.0.113.7").To16()
	if !bytes.Equal(header[16:32], want) {
		t.Errorf("source address = %v, want the IPv4-mapped form %v", header[16:32], want)
	}
}

func TestEncodeProxyV2HeaderRejectsNonTCP(t *testing.T) {
	// A UDP address has no meaning here, and silently encoding something wrong
	// would be worse than refusing.
	udp := &net.UDPAddr{IP: net.ParseIP("203.0.113.7"), Port: 51234}
	tcp := &net.TCPAddr{IP: net.ParseIP("192.168.1.10"), Port: 25565}

	if _, err := EncodeProxyV2Header(udp, tcp); err == nil {
		t.Error("accepted a non-TCP source")
	}
	if _, err := EncodeProxyV2Header(tcp, udp); err == nil {
		t.Error("accepted a non-TCP destination")
	}
}

func TestProxyV2SignatureCannotBeMistakenForAFrame(t *testing.T) {
	// A backend without PROXY protocol enabled reads the first VarInt as a frame
	// length. The signature must not look like a length that would make it wait
	// for an enormous frame: 0x0D is 13 bytes, which is short, and the following
	// bytes fail to parse as a packet id and payload. This test pins the first
	// byte's value so that a future change to the signature is a deliberate one.
	if proxyV2Signature[0] != 0x0D {
		t.Errorf("signature starts with 0x%02X; a backend without PROXY protocol "+
			"support reads this as a frame length", proxyV2Signature[0])
	}
}
