package mcproto

import (
	"fmt"
	"net"
)

// proxyV2Signature is the 12-byte preamble that tells a backend a PROXY protocol
// v2 header follows. It is intentionally not valid as the start of a Minecraft
// frame, so a backend with PROXY protocol enabled can tell the two apart, and a
// backend without it enabled fails fast rather than misreading the stream.
const proxyV2Signature = "\r\n\r\n\x00\r\nQUIT\n"

const (
	proxyV2VersionCommand = 0x21 // version 2, command PROXY
	proxyV2FamilyTCP4     = 0x11 // AF_INET, STREAM
	proxyV2FamilyTCP6     = 0x21 // AF_INET6, STREAM
)

// EncodeProxyV2Header builds a PROXY protocol v2 header for a TCP connection.
//
// src is the client as larxy saw it and dst is the address the client believed it
// was connecting to, which is larxy's own listening socket. That is the meaning
// the specification gives the two addresses: dst is the original destination, not
// the backend larxy dialled on the client's behalf.
//
// Only TCP over IP is expressible, which is all larxy ever forwards.
func EncodeProxyV2Header(src, dst net.Addr) ([]byte, error) {
	srcTCP, ok := src.(*net.TCPAddr)
	if !ok {
		return nil, fmt.Errorf("proxy protocol: source address is %T, not a TCP address", src)
	}
	dstTCP, ok := dst.(*net.TCPAddr)
	if !ok {
		return nil, fmt.Errorf("proxy protocol: destination address is %T, not a TCP address", dst)
	}
	if srcTCP.IP == nil || dstTCP.IP == nil {
		return nil, fmt.Errorf("proxy protocol: an address has no IP")
	}

	// Both ends IPv4 is the common case and gets the compact form. A mismatch —
	// an IPv4 client reaching an IPv6 listener — is expressed by widening the IPv4
	// side to its IPv4-mapped IPv6 form, which is what the specification requires
	// and what HAProxy does.
	family := byte(proxyV2FamilyTCP4)
	var srcBytes, dstBytes []byte
	if srcTCP.IP.To4() != nil && dstTCP.IP.To4() != nil {
		srcBytes = srcTCP.IP.To4()
		dstBytes = dstTCP.IP.To4()
	} else {
		family = proxyV2FamilyTCP6
		srcBytes = srcTCP.IP.To16()
		dstBytes = dstTCP.IP.To16()
		if srcBytes == nil || dstBytes == nil {
			return nil, fmt.Errorf("proxy protocol: could not express an address as 16 bytes")
		}
	}

	addressLength := len(srcBytes) + len(dstBytes) + 4 // two addresses and two ports
	out := make([]byte, 0, 16+addressLength)
	out = append(out, proxyV2Signature...)
	out = append(out, proxyV2VersionCommand, family)
	out = append(out, byte(addressLength>>8), byte(addressLength))
	out = append(out, srcBytes...)
	out = append(out, dstBytes...)
	out = append(out, byte(srcTCP.Port>>8), byte(srcTCP.Port))
	out = append(out, byte(dstTCP.Port>>8), byte(dstTCP.Port))
	return out, nil
}

// ProxyV2HeaderLength is the fixed part of the header, before the addresses.
const ProxyV2HeaderLength = 16
