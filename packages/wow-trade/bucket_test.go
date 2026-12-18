package main

import "testing"

func TestLastName(t *testing.T) {
	for in, want := range map[string]string{
		"                           PRE 2026/\n                           PRE 2027/\n":                                   "2027/",
		"2026-12-15 16:20:16     588204 20261216T001925Z.tar.zst\n2026-12-15 16:23:16 594223 20261216T002310Z.tar.zst\n": "20261216T002310Z.tar.zst",
		"": "",
	} {
		if got := lastName(in); got != want {
			t.Errorf("lastName(%q) = %q, want %q", in, got, want)
		}
	}
}
