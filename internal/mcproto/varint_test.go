package mcproto

import (
	"bytes"
	"errors"
	"testing"
)

func TestReadVarInt(t *testing.T) {
	tests := []struct {
		name    string
		encoded []byte
		want    int32
		width   int
	}{
		{"zero", []byte{0x00}, 0, 1},
		{"one", []byte{0x01}, 1, 1},
		{"127 fits in one byte", []byte{0x7F}, 127, 1},
		{"128 needs two bytes", []byte{0x80, 0x01}, 128, 2},
		{"25565 is a three byte value", []byte{0xDD, 0xC7, 0x01}, 25565, 3},
		// Negative numbers are plain two's complement, not ZigZag, so they always
		// occupy the full five bytes.
		{"minus one is five bytes", []byte{0xFF, 0xFF, 0xFF, 0xFF, 0x0F}, -1, 5},
		{"int32 minimum", []byte{0x80, 0x80, 0x80, 0x80, 0x08}, -2147483648, 5},
		// Over-long encodings are legal on the wire; a decoder must accept them.
		{"over-long encoding of one", []byte{0x81, 0x00}, 1, 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, width, err := ReadVarInt(bytes.NewReader(tc.encoded))
			if err != nil {
				t.Fatalf("ReadVarInt(% x) returned error: %v", tc.encoded, err)
			}
			if got != tc.want {
				t.Errorf("value = %d, want %d", got, tc.want)
			}
			if width != tc.width {
				t.Errorf("width = %d, want %d", width, tc.width)
			}
		})
	}
}

func TestReadVarIntRejectsTooManyBytes(t *testing.T) {
	// Five bytes each with the continuation bit set is not a valid VarInt.
	_, _, err := ReadVarInt(bytes.NewReader([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF}))
	if !errors.Is(err, ErrVarIntTooBig) {
		t.Fatalf("err = %v, want ErrVarIntTooBig", err)
	}
}

func TestAppendVarIntRoundTrips(t *testing.T) {
	values := []int32{0, 1, 2, 127, 128, 255, 2147483647, -1, -2147483648, 25565, 767}
	for _, v := range values {
		encoded := AppendVarInt(nil, v)

		if got := len(encoded); got != VarIntLen(v) {
			t.Errorf("VarIntLen(%d) = %d but the encoding is %d bytes", v, VarIntLen(v), got)
		}

		decoded, width, err := ReadVarInt(bytes.NewReader(encoded))
		if err != nil {
			t.Errorf("round trip of %d failed: %v", v, err)
			continue
		}
		if decoded != v {
			t.Errorf("round trip of %d produced %d", v, decoded)
		}
		if width != len(encoded) {
			t.Errorf("reported width %d for a %d byte encoding of %d", width, len(encoded), v)
		}
	}
}

func TestStringRoundTrip(t *testing.T) {
	for _, s := range []string{"", "localhost", "survival.example.com", "§1\u00a7"} {
		encoded := AppendString(nil, s)
		decoded, err := ReadString(bytes.NewReader(encoded))
		if err != nil {
			t.Fatalf("ReadString(%q): %v", s, err)
		}
		if decoded != s {
			t.Errorf("round trip of %q produced %q", s, decoded)
		}
	}
}

func TestReadStringRejectsInvalidUTF8(t *testing.T) {
	// A length of one followed by a lone continuation byte.
	if _, err := ReadString(bytes.NewReader([]byte{0x01, 0x80})); !errors.Is(err, ErrInvalidUTF8) {
		t.Fatalf("err = %v, want ErrInvalidUTF8", err)
	}
}

func TestReadStringRejectsNegativeLength(t *testing.T) {
	if _, err := ReadString(bytes.NewReader(AppendVarInt(nil, -1))); !errors.Is(err, ErrNegativeLength) {
		t.Fatalf("err = %v, want ErrNegativeLength", err)
	}
}
