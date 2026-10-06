package mcproto

import "encoding/json"

// EncodeLoginDisconnect builds the packet that refuses a login with a reason.
//
// The reason is a String holding a JSON text component. It is tempting to reach
// for NBT here, because the *play-state* disconnect did move to NBT in 1.20.3 —
// but the login state never did. Three independent sources agree it is a string:
// minecraft-data declares the field a string for every version from 1.8 through
// 26.1, minecraft-protocol encodes and decodes it as one, and an unrelated proxy
// reads and writes it as a plain length-prefixed string.
//
// An earlier version of this function switched to NBT at protocol 765 on the
// mistaken assumption above. A client refused to parse the result, reporting a
// length being read where a tag was expected, and the player would have seen a
// protocol error instead of the reason. The protocol number is not a parameter
// here because nothing about the encoding depends on it.
func EncodeLoginDisconnect(reason string) []byte {
	doc, err := json.Marshal(map[string]string{"text": reason})
	if err != nil {
		// Marshalling a map of strings cannot fail, but a plain default is better
		// than a panic on a path that only runs when something else is wrong.
		doc = []byte(`{"text":"disconnected"}`)
	}
	return EncodeFrame(PacketIDLoginDisconnect, AppendString(nil, string(doc)))
}
