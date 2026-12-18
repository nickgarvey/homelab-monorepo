package main

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestReconcile(t *testing.T) {
	st := &BookState{Opening: 500, First: 50, Last: 100}
	var rest int64
	var gap *BookGap
	// A small difference is booked at the snapshot and not recorded.
	if rest, gap = reconcile(st, 600, 200, 200); rest != 100 || gap != nil || st.Suspect != nil || st.Last != 200 {
		t.Fatalf("small: %+v, %d", st, rest)
	}
	// A large one is a suspect first; the same snapshot read again leaves it so.
	for range 2 {
		if rest, gap = reconcile(st, 100500, 300, 300); rest != 100000 || gap != nil || st.Suspect == nil || len(st.Gaps) != 0 {
			t.Fatalf("suspect: %+v, %d, %v", st, rest, gap)
		}
	}
	// The next snapshot still has it: a gap dated when it was first seen.
	rest, gap = reconcile(st, 100550, 400, 400)
	want := BookGap{From: 200, To: 300, Gold: 100000}
	if gap == nil || *gap != want || rest != 50 || !reflect.DeepEqual(st.Gaps, []BookGap{want}) || st.Suspect != nil || st.Opening != 500 {
		t.Fatalf("gap: %+v, %d, %v", st, rest, gap)
	}
	// Booked: the books agree again.
	if rest, gap = reconcile(st, 100500, 500, 500); rest != 0 || gap != nil || len(st.Gaps) != 1 {
		t.Fatalf("after: %+v, %d, %v", st, rest, gap)
	}
	// One snapshot off and the next one right: nothing is recorded.
	reconcile(st, 500, 600, 600)
	if rest, gap = reconcile(st, 100500, 700, 700); rest != 0 || gap != nil || len(st.Gaps) != 1 || st.Suspect != nil {
		t.Fatalf("transient: %+v, %d, %v", st, rest, gap)
	}

	// Purchases in the mail: no gap however many saves, until the mailbox is
	// seen and logs them.
	for at := int64(710); at < 740; at += 10 {
		if rest, gap = reconcile(st, -200000, at, 705); rest != -300500 || gap != nil || st.Suspect == nil || st.Suspect.To != 710 {
			t.Fatalf("in the mail: %+v, %d, %v", st, rest, gap)
		}
	}
	if ev := gapEvents(st, rest, 730); ev[1].Kind != "in_transit" {
		t.Errorf("suspect booked as %+v", ev[1])
	}
	if rest, gap = reconcile(st, 100500, 750, 745); rest != 0 || gap != nil || st.Suspect != nil || len(st.Gaps) != 1 {
		t.Fatalf("collected: %+v, %d, %v", st, rest, gap)
	}

	// Logs that start at another time have lost entries.
	if err := checkFirst(st, 50); err != nil {
		t.Error(err)
	}
	if checkFirst(st, 60) == nil {
		t.Error("logs that lost their oldest entry are accepted")
	}

	p := filepath.Join(t.TempDir(), "d", "gaps.json")
	if _, err := readBookState(p); err == nil {
		t.Fatal("a missing file is no error")
	}
	if err := writeBookState(p, st); err != nil {
		t.Fatal(err)
	}
	if got, err := readBookState(p); err != nil || !reflect.DeepEqual(got, st) {
		t.Fatalf("read back %+v, %v", got, err)
	}
	ev := gapEvents(st, -7, 700)
	if len(ev) != 2 || ev[0].Time != 300 || ev[0].Gold != 100000 || ev[1].Time != 700 || ev[1].Gold != -7 {
		t.Errorf("events %+v", ev)
	}
}
