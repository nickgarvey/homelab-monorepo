package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestCommandHelp(t *testing.T) {
	want := map[string][]string{
		"sync":    {"No flags."},
		"fresh":   {"--interval 2h|8h|24h", "--buy", "--json"},
		"carry":   {"--interval", "--budget GOLD", "--direction both|110-116|116-110", "--md"},
		"recipes": {"--interval", "--md"},
		"gear":    {"--interval", "--md", "--reuse"},
		"status":  {"--interval", "--md"},
		"flags":   {"--interval", "--md"},
		"plan":    {"--interval", "--cap GOLD", "--dry-run", "--force", "--no-gear", "--tier conservative|balanced|high", "--md"},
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
	// recipes has no --reuse.
	var out bytes.Buffer
	if code, err := run([]string{"recipes", "--reuse"}, &out, time.Now()); code != 2 || err == nil {
		t.Errorf("recipes --reuse: %d %v", code, err)
	}
	if code, _ := run([]string{"--help"}, &out, time.Now()); code != 0 || !strings.Contains(out.String(), "<command> --help") {
		t.Errorf("top-level help: %q", out.String())
	}
}
