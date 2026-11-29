package main

import (
	"bytes"
	"testing"
)

// Vectors from LibDeflate:EncodeForPrint under LuaJIT.
func TestDecodeForPrint(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"Ob", "h"},
		{"Ovg", "he"},
		{"OvgB", "hel"},
		{"OvgBS9g", "hello"},
		{"a8pGba", "\x00\xff\x80\x01"},
		{" \tOvgBS9g\r\n", "hello"},
	} {
		got, err := decodeForPrint(c.in)
		if err != nil {
			t.Fatalf("decodeForPrint(%q): %v", c.in, err)
		}
		if !bytes.Equal(got, []byte(c.want)) {
			t.Errorf("decodeForPrint(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"O", "Ov-g", "Ov g"} {
		if _, err := decodeForPrint(bad); err == nil {
			t.Errorf("decodeForPrint(%q) succeeded", bad)
		}
	}
}
