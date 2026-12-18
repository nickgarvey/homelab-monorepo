package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestCommandHelp(t *testing.T) {
	want := map[string][]string{
		"sync":     {"No flags."},
		"fresh":    {"--interval 2h|8h|24h", "--buy"},
		"status":   {"--interval", "--md"},
		"flags":    {"--interval", "--md"},
		"advice":   {"--interval", "--write", "--md"},
		"values":   {"--interval", "--write", "--refresh", "--md"},
		"plan":     {"--interval", "--cap GOLD", "--dry-run", "--force", "--no-gear", "--at", "--md"},
		"autoplan": {"No flags."},
	}
	for cmd, flags := range want {
		for _, h := range []string{"--help", "-h"} {
			var out bytes.Buffer
			code, err := run([]string{cmd, h}, &out, time.Now())
			if code != 0 || err != nil {
				t.Errorf("%s %s: exit %d, %v", cmd, h, code, err)
			}
			s := out.String()
			if !strings.HasPrefix(s, "usage: wow-trade "+cmd+" [flags]\n") || !strings.Contains(s, commandHelp[cmd]) {
				t.Errorf("%s %s: %q", cmd, h, s)
			}
			for _, f := range flags {
				if !strings.Contains(s, f) {
					t.Errorf("%s %s: no %q in %q", cmd, h, f, s)
				}
			}
		}
	}
	// fresh has no --source.
	var out bytes.Buffer
	if code, err := run([]string{"fresh", "--source", "116"}, &out, time.Now()); code != 2 || err == nil {
		t.Errorf("fresh --source: %d %v", code, err)
	}
	if code, err := run([]string{"carry"}, &out, time.Now()); code != 2 || err == nil {
		t.Errorf("carry: %d %v", code, err)
	}
	if code, _ := run([]string{"--help"}, &out, time.Now()); code != 0 || !strings.Contains(out.String(), "<command> --help") {
		t.Errorf("top-level help: %q", out.String())
	}
}
