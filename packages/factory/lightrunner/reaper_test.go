package lightrunner

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type fakeRuns map[string]RunState

func (f fakeRuns) RunState(_ context.Context, run string) (RunState, error) {
	if run == "broken" {
		return RunUnknown, errors.New("lookup failed")
	}
	return f[run], nil
}

func TestReap(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	f := NewFake()
	r := newRunner(f)
	r.Now = func() time.Time { return now }

	make_ := func(s Stage, age time.Duration) string {
		f.Now = func() time.Time { return now.Add(-age) }
		l, err := r.Begin(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return l.Sandbox
	}
	active := make_(Stage{Run: "active", Worker: "foreman"}, time.Hour)
	activeFresh := make_(Stage{Run: "active", Worker: "cold-reader", Fresh: true, Key: "k"}, time.Hour)
	finished := make_(Stage{Run: "finished", Worker: "judge"}, time.Minute)
	unknownOld := make_(Stage{Run: "gone", Worker: "foreman"}, time.Hour)
	unknownNew := make_(Stage{Run: "new", Worker: "foreman"}, time.Minute)
	broken := make_(Stage{Run: "broken", Worker: "foreman"}, time.Hour)
	// A sandbox with the runner's label and no run.
	if err := f.Create(ctx, "fw-nolabel", Spec{Labels: map[string]string{ManagedByLabel: ManagedBy}}); err != nil {
		t.Fatal(err)
	}
	f.Sandboxes["fw-nolabel"].CreatedAt = now.Add(-time.Hour)
	// Someone else's sandbox.
	if err := f.Create(ctx, "chat-x-1", Spec{Labels: map[string]string{ManagedByLabel: "agents-worker"}}); err != nil {
		t.Fatal(err)
	}

	reaped, err := r.Reap(ctx, fakeRuns{"active": RunActive, "finished": RunFinished})
	if err == nil {
		t.Error("a failed run lookup was not reported")
	}
	var names []string
	for _, x := range reaped {
		names = append(names, x.Sandbox)
	}
	slices.Sort(names)
	want := []string{finished, unknownOld, "fw-nolabel"}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("reaped %v, want %v", names, want)
	}
	for _, keep := range []string{active, activeFresh, unknownNew, broken, "chat-x-1"} {
		if f.Phase(keep) == "" {
			t.Errorf("%s was reaped", keep)
		}
	}
}
