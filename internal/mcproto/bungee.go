package mcproto

import (
	"crypto/md5"
	"fmt"
)

// BungeeCord-style forwarding.
//
// The client address and the player's identity are smuggled through the
// handshake's server address field, as four NUL-separated parts:
//
//	host \0 clientIP \0 uuid \0 properties
//
// A backend configured for it splits that field and trusts the result, which is
// why it must only ever be pointed at by a proxy — and why enabling it makes the
// backend accept unverified addresses from anyone who can reach it.

// OfflineUUID returns the UUID a server running online-mode=false derives from a
// player name.
//
// It is the MD5 of "OfflinePlayer:<name>" with the version and variant bits
// stamped in, rendered in the dashed form. larxy cannot know an account's real
// UUID, because it never terminates encryption and so never sees the session the
// account authenticated with; the offline form is the one the backend would
// compute for itself, so forwarding it changes nothing about identity and lets the
// address through.
func OfflineUUID(name string) string {
	sum := md5.Sum([]byte("OfflinePlayer:" + name))
	sum[6] = (sum[6] & 0x0f) | 0x30 // version 3 (name-based, MD5)
	sum[8] = (sum[8] & 0x3f) | 0x80 // IETF variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// BungeeForwardedHost builds the value that goes into the handshake's server
// address field.
//
// properties is the JSON array of profile properties, which larxy has none of and
// sends as an empty array — the same thing a proxy with nothing to add sends.
func BungeeForwardedHost(host, clientIP, uuid, properties string) string {
	return host + "\x00" + clientIP + "\x00" + uuid + "\x00" + properties
}

// EncodeBungeeHandshake builds a handshake carrying the forwarding fields.
//
// Note the length constraint this inherits: the protocol caps the server address
// at 255 bytes in vanilla, and the forwarding fields add roughly 86. Max-length
// hostnames therefore overflow it on vanilla, Fabric and Forge, exactly as they do
// with BungeeCord itself. Paper raised its own limit to 32767.
func EncodeBungeeHandshake(protocolVersion int32, host string, port uint16, nextState int32, clientIP, uuid, properties string) []byte {
	return EncodeHandshake(protocolVersion,
		BungeeForwardedHost(host, clientIP, uuid, properties), port, nextState)
}
