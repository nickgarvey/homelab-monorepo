package lightrunner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

var testPolicy = map[string]any{
	"version":           1,
	"filesystem_policy": map[string]any{"read_write": []any{"/sandbox"}},
}

func testTypes() StaticTypes {
	t := AgentType{
		Image:     "oci.garvey.sh/factory-light:published",
		Cmd:       []string{"/bin/sleep", "infinity"},
		Policy:    testPolicy,
		Providers: []string{"factory-litellm", "alpine-packages"},
	}
	return StaticTypes{"factory-foreman": t, "factory-cold-reader": t, "factory-judge": t}
}

func newRunner(f *Fake) *Runner {
	return &Runner{Gateway: f, Types: testTypes(), ReadyTimeout: 50 * time.Millisecond,
		DeleteTimeout: 50 * time.Millisecond, PollInterval: time.Millisecond}
}

func calls(f *Fake, name string, methods ...string) []string {
	var out []string
	for _, c := range f.Calls {
		for _, m := range methods {
			if c == m+" "+name {
				out = append(out, m)
			}
		}
	}
	return out
}

func TestSandboxName(t *testing.T) {
	a := SandboxName(Stage{Run: "r1", Worker: "foreman"})
	if len(a) > 19 || a[:3] != "fw-" {
		t.Fatalf("name %q", a)
	}
	if a != SandboxName(Stage{Run: "r1", Worker: "foreman", Image: "x"}) {
		t.Fatal("name depends on the image")
	}
	names := map[string]bool{a: true}
	for _, s := range []Stage{
		{Run: "r2", Worker: "foreman"},
		{Run: "r1", Worker: "judge"},
		{Run: "r1", Worker: "foreman", Fresh: true, Key: "x"},
		{Run: "r1", Worker: "foreman", Fresh: true, Key: "y"},
	} {
		n := SandboxName(s)
		if len(n) > 19 || names[n] {
			t.Fatalf("name %q for %+v: too long or repeated", n, s)
		}
		names[n] = true
	}
}

func TestStageValidation(t *testing.T) {
	r := newRunner(NewFake())
	for _, s := range []Stage{
		{Run: "", Worker: "foreman"},
		{Run: "a/b", Worker: "foreman"},
		{Run: "-a", Worker: "foreman"},
		{Run: "r", Worker: "Foreman"},
		{Run: "r", Worker: "cold-reader", Fresh: true},
		{Run: "r", Worker: "foreman", Key: "k"},
	} {
		if _, err := r.Begin(context.Background(), s); err == nil {
			t.Errorf("Begin(%+v) succeeded", s)
		}
	}
}

// One worker's sandbox lives through the run: created, stopped, started,
// stopped, deleted at the run's end.
func TestWorkerLifecycle(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	r := newRunner(f)
	s := Stage{Run: "run-1", Worker: "foreman", Image: "oci.garvey.sh/factory-light@sha256:abc"}

	l, err := r.Begin(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if !l.New || l.Sandbox != SandboxName(s) {
		t.Fatalf("first lease %+v", l)
	}
	spec := f.Sandboxes[l.Sandbox].Spec
	if spec.Image != s.Image {
		t.Errorf("image %q, want the stage's", spec.Image)
	}
	if spec.PodLabels[TypePodLabel] != "factory-foreman" {
		t.Errorf("pod labels %v", spec.PodLabels)
	}
	if spec.Labels[ManagedByLabel] != ManagedBy || spec.Labels[RunLabel] != "run-1" || spec.Labels[WorkerLabel] != "foreman" || spec.Labels[FreshLabel] != "" {
		t.Errorf("labels %v", spec.Labels)
	}
	if !slices.Equal(spec.Providers, []string{"factory-litellm", "alpine-packages"}) {
		t.Errorf("providers %v", spec.Providers)
	}

	if err := r.End(ctx, s); err != nil {
		t.Fatal(err)
	}
	if p := f.Phase(l.Sandbox); p != PhaseStopped {
		t.Fatalf("after End: phase %s", p)
	}

	l2, err := r.Begin(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if l2.New || l2.Sandbox != l.Sandbox {
		t.Fatalf("second lease %+v", l2)
	}
	if got := calls(f, l.Sandbox, "create", "start", "stop", "delete"); !slices.Equal(got, []string{"create", "stop", "start"}) {
		t.Fatalf("calls %v", got)
	}

	// Begin again while it runs (a retried activity) uses it as it is.
	if l3, err := r.Begin(ctx, s); err != nil || l3.New {
		t.Fatalf("Begin on a running sandbox: %+v, %v", l3, err)
	}
	// End twice is fine.
	for range 2 {
		if err := r.End(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	other, err := r.Begin(ctx, Stage{Run: "run-2", Worker: "foreman"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Sandboxes[other.Sandbox].Spec.Image != "oci.garvey.sh/factory-light:published" {
		t.Error("a stage with no image does not get the type's")
	}

	deleted, err := r.EndRun(ctx, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(deleted, []string{l.Sandbox}) || f.Phase(l.Sandbox) != "" {
		t.Fatalf("EndRun deleted %v", deleted)
	}
	if f.Phase(other.Sandbox) == "" {
		t.Fatal("EndRun deleted another run's sandbox")
	}
	if deleted, err := r.EndRun(ctx, "run-1"); err != nil || len(deleted) != 0 {
		t.Fatalf("EndRun again: %v, %v", deleted, err)
	}
}

// A lost sandbox (phase Error, being deleted, gone, or never ready) is
// replaced, and the lease says New so the caller hands the workspace in
// again.
func TestWorkerSandboxReplaced(t *testing.T) {
	ctx := context.Background()
	s := Stage{Run: "run-1", Worker: "judge"}
	name := SandboxName(s)
	for _, tc := range []struct {
		name    string
		breakIt func(f *Fake)
	}{
		{"error", func(f *Fake) { f.SetPhase(name, PhaseError) }},
		{"deleting", func(f *Fake) { f.SetPhase(name, PhaseDeleting) }},
		{"stuck starting", func(f *Fake) { f.Stuck[name] = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := NewFake()
			r := newRunner(f)
			if _, err := r.Begin(ctx, s); err != nil {
				t.Fatal(err)
			}
			if err := r.End(ctx, s); err != nil {
				t.Fatal(err)
			}
			tc.breakIt(f)
			l, err := r.Begin(ctx, s)
			if tc.name == "stuck starting" {
				// The replacement is stuck too, so Begin fails and leaves
				// nothing behind.
				if err == nil {
					t.Fatalf("Begin succeeded on a stuck sandbox: %+v", l)
				}
				if f.Phase(name) != "" {
					t.Fatalf("stuck replacement left in phase %s", f.Phase(name))
				}
				delete(f.Stuck, name)
				l, err = r.Begin(ctx, s)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !l.New || f.Phase(name) != PhaseReady {
				t.Fatalf("lease %+v, phase %s", l, f.Phase(name))
			}
		})
	}
}

func TestBeginRefusesAForeignSandbox(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	r := newRunner(f)
	s := Stage{Run: "run-1", Worker: "foreman"}
	if err := f.Create(ctx, SandboxName(s), Spec{Labels: map[string]string{RunLabel: "other"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Begin(ctx, s); err == nil {
		t.Fatal("Begin used another run's sandbox")
	}
}

// Cold reads get a new sandbox every time, deleted at the stage's end, even
// when the worker has a run sandbox too.
func TestFreshStage(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	r := newRunner(f)
	s := Stage{Run: "run-1", Worker: "cold-reader", Fresh: true, Key: "cold_read/1"}

	l, err := r.Begin(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if !l.New || l.Sandbox[:3] != "ff-" {
		t.Fatalf("lease %+v", l)
	}
	if f.Sandboxes[l.Sandbox].Spec.Labels[FreshLabel] != "true" {
		t.Error("no fresh label")
	}

	// A retried attempt at the same key gets a new sandbox, not the old one.
	l2, err := r.Begin(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if got := calls(f, l.Sandbox, "create", "delete"); !slices.Equal(got, []string{"delete", "create", "delete", "create"}) || !l2.New {
		t.Fatalf("calls %v, lease %+v", got, l2)
	}

	if err := r.End(ctx, s); err != nil {
		t.Fatal(err)
	}
	if f.Phase(l.Sandbox) != "" {
		t.Fatal("End kept a fresh sandbox")
	}

	next, err := r.Begin(ctx, Stage{Run: "run-1", Worker: "cold-reader", Fresh: true, Key: "cold_read/2"})
	if err != nil {
		t.Fatal(err)
	}
	if next.Sandbox == l.Sandbox {
		t.Fatal("the next visit reused the sandbox name")
	}
}

func TestBeginWaitsForAStoppingSandbox(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	r := newRunner(f)
	r.ReadyTimeout = time.Second
	s := Stage{Run: "run-1", Worker: "foreman"}
	if _, err := r.Begin(ctx, s); err != nil {
		t.Fatal(err)
	}
	name := SandboxName(s)
	f.SetPhase(name, PhaseStopping)
	go func() {
		time.Sleep(20 * time.Millisecond)
		f.SetPhase(name, PhaseStopped)
	}()
	l, err := r.Begin(ctx, s)
	if err != nil || l.New {
		t.Fatalf("lease %+v, %v", l, err)
	}
	if f.Phase(name) != PhaseReady {
		t.Fatalf("phase %s", f.Phase(name))
	}
}

func TestGatewayErrorsAreReturned(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	r := newRunner(f)
	s := Stage{Run: "run-1", Worker: "foreman"}
	boom := errors.New("boom")
	f.Fail["create "+SandboxName(s)] = boom
	if _, err := r.Begin(ctx, s); !errors.Is(err, boom) {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := r.Begin(ctx, Stage{Run: "run-1", Worker: "implementer"}); err == nil {
		t.Fatal("Begin for a worker with no published type succeeded")
	}
}

func TestDesiredStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	data := `{"types": {"factory-judge": {
		"image": {"ref": "oci.garvey.sh/factory-light:abc", "cmd": ["/bin/sleep", "infinity"], "archive": "/nix/store/x"},
		"policy": {"file": "/nix/store/p", "spec": {"version": 1}},
		"providers": ["factory-litellm"], "env": {}, "resources": {"cpu": null, "memory": "4Gi"},
		"session": {}, "version": "v"}}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	src := DesiredStateFile{Path: path}
	got, err := src.AgentType("factory-judge")
	if err != nil {
		t.Fatal(err)
	}
	if got.Image != "oci.garvey.sh/factory-light:abc" || got.CPU != nil || *got.Memory != "4Gi" || got.Policy["version"] != float64(1) {
		t.Fatalf("type %+v", got)
	}
	if _, err := src.AgentType("factory-foreman"); err == nil {
		t.Fatal("an unpublished type was found")
	}
}
