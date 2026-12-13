package main

import (
	"os"
	"testing"
)

// TestMain runs the tests with an empty home directory, so the user's own
// commodities and estimated entries (wowTradeFile) stay out of them.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "journalator-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
