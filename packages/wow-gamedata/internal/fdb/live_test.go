package fdb

import (
	"os"
	"testing"
	"time"
)

// TestLiveDump encodes a full release when FOREVER_JSON names a local
// forever.json (decompressed), and logs each table's counts and size.
func TestLiveDump(t *testing.T) {
	path := os.Getenv("FOREVER_JSON")
	if path == "" {
		t.Skip("FOREVER_JSON not set")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	d, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, tb := range tables {
		total += len(tb.Parquet)
		t.Logf("%-10s entries %7d rows %8d mismatched %5d skipped %3d raw %-5v %8d bytes",
			tb.Name, tb.Entries, tb.Rows, tb.Mismatched, tb.Skipped, tb.Raw, len(tb.Parquet))
	}
	t.Logf("build %s hash %s: %d tables, %d bytes of Parquet, in %s", d.Build, d.Hash, len(tables), total, time.Since(start))
}
