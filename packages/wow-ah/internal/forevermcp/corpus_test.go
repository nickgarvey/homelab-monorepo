package forevermcp

import (
	"slices"
	"testing"
)

func TestCaveat(t *testing.T) {
	for _, x := range []struct {
		source   string
		blizzard bool
		want     bool
	}{
		{"forums-us", false, false}, {"forums-us", true, false}, {"tavern", false, false},
		{"forums-us-bugs", false, true}, {"forums-us-bugs", true, true}, {"forums-us-ptr", true, true},
	} {
		if got := caveat(x.source, x.blizzard) != ""; got != x.want {
			t.Errorf("%s, Blizzard %t: caveat %t", x.source, x.blizzard, got)
		}
	}
	if caveat("forums-us-bugs", true) == caveat("forums-us-bugs", false) {
		t.Error("a Blizzard passage has the players' caveat")
	}
}

func TestFiltersBugReports(t *testing.T) {
	const leftOut = "(source <> 'forums-us-bugs' OR 'staff' = ANY(roles))"
	for _, x := range []struct {
		in   CorpusSearchIn
		want bool
		args int
	}{
		{CorpusSearchIn{}, true, 0},
		{CorpusSearchIn{Since: "2026-12-01"}, true, 1},
		{CorpusSearchIn{Source: "forums-us-bugs"}, false, 1},
		{CorpusSearchIn{Source: "forums-us", Since: "2026-12-01"}, false, 2},
	} {
		where, args, err := x.in.filters()
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(where, leftOut); got != x.want || len(args) != x.args {
			t.Errorf("%+v: %q with %d args", x.in, where, len(args))
		}
	}
	if _, _, err := (CorpusSearchIn{Source: "reddit"}).filters(); err == nil {
		t.Error("an unknown source is accepted")
	}
}
