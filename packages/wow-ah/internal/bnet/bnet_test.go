package bnet

import (
	"testing"
	"time"
)

func TestParseHTTPTime(t *testing.T) {
	want := time.Date(2026, 12, 1, 2, 26, 12, 0, time.UTC)
	for _, v := range []string{
		"Tue, 01 Dec 2026 02:26:12 GMT",
		"Tue, 1 Dec 2026 02:26:12 GMT", // as Battle.net sends it
	} {
		got, err := parseHTTPTime(v)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseHTTPTime(%q) = %v, %v; want %v", v, got, err, want)
		}
	}
	if _, err := parseHTTPTime("yesterday"); err == nil {
		t.Error("parseHTTPTime accepted garbage")
	}
}
