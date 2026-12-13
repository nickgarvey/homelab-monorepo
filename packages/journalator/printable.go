package main

import (
	"bytes"
	"compress/flate"
	"errors"
	"fmt"
	"io"
)

// printAlphabet is LibDeflate's EncodeForPrint alphabet: value i is
// printAlphabet[i].
const printAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789()"

var printValue = func() [256]int8 {
	var t [256]int8
	for i := range t {
		t[i] = -1
	}
	for i := 0; i < len(printAlphabet); i++ {
		t[printAlphabet[i]] = int8(i)
	}
	return t
}()

// decodeForPrint is LibDeflate:DecodeForPrint. Each character carries 6 bits,
// least significant first: four characters make three bytes, and a shorter
// final group yields as many whole bytes as its bits fill. Leading and
// trailing control characters and spaces are ignored.
func decodeForPrint(s string) ([]byte, error) {
	trim := func(c byte) bool { return c <= ' ' || c == 0x7f }
	for len(s) > 0 && trim(s[0]) {
		s = s[1:]
	}
	for len(s) > 0 && trim(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	if len(s) == 1 {
		return nil, errors.New("printable data is one character long")
	}
	out := make([]byte, 0, len(s)*3/4)
	var cache uint32
	bits := 0
	for i := 0; i < len(s); i++ {
		v := printValue[s[i]]
		if v < 0 {
			return nil, fmt.Errorf("byte %q at offset %d is not in the EncodeForPrint alphabet", s[i], i)
		}
		cache |= uint32(v) << bits
		bits += 6
		if bits >= 24 {
			out = append(out, byte(cache), byte(cache>>8), byte(cache>>16))
			cache, bits = 0, 0
		}
	}
	for bits >= 8 {
		out = append(out, byte(cache))
		cache >>= 8
		bits -= 8
	}
	return out, nil
}

// unarchive reverses Archivist:Archive: printable text, then raw DEFLATE,
// then LibSerialize. It returns every value in the serialized stream.
func unarchive(encoded string) ([]Value, error) {
	compressed, err := decodeForPrint(encoded)
	if err != nil {
		return nil, err
	}
	serialized, err := io.ReadAll(flate.NewReader(bytes.NewReader(compressed)))
	if err != nil {
		return nil, fmt.Errorf("inflate: %w", err)
	}
	return Deserialize(serialized)
}
