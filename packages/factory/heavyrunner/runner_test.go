package heavyrunner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homelab/factory/harness"
)

const base = "0123456789abcdef0123456789abcdef01234567"

// fakeVM stands in for factory-heavy-vm.service: Boot runs fn, as the
// guest would, writing out/.
type fakeVM struct {
	mu     sync.Mutex
	boots  int
	stops  int
	fn     func(ctx context.Context) error
	events []string
}

func (f *fakeVM) Boot(ctx context.Context) error {
	f.mu.Lock()
	f.boots++
	f.events = append(f.events, "boot")
	f.mu.Unlock()
	if f.fn == nil {
		return nil
	}
	return f.fn(ctx)
}

func (f *fakeVM) Stop(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops++
	f.events = append(f.events, "stop")
	return nil
}

type fakeSource struct{ requests []StageRequest }

func (f *fakeSource) Bundle(_ context.Context, req StageRequest, dst string) (string, string, error) {
	f.requests = append(f.requests, req)
	return WorkspaceRef, base, os.WriteFile(dst, []byte("bundle of "+req.Ref), 0o644)
}

type fixture struct {
	r   *Runner
	vm  *fakeVM
	src *fakeSource
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	vm := &fakeVM{}
	src := &fakeSource{}
	r := &Runner{VM: vm, Source: src, In: filepath.Join(dir, "in"), Out: filepath.Join(dir, "out"),
		State: filepath.Join(dir, "state"), HeartbeatEvery: 5 * time.Millisecond}
	return &fixture{r: r, vm: vm, src: src}
}

func request() StageRequest {
	return StageRequest{RunID: "run-1", Stage: "implement", Visit: 1, Attempt: 1, Worker: "implementer",
		Model: "factory-implementer", Prompt: "Make the change.", Repo: "/srv/repo.git", Ref: "refs/heads/factory/run-1",
		TimeLimit: time.Minute}
}

// guestOut writes what a guest leaves in out/ (Host makes out/ afresh).
func guestOut(t *testing.T, out string, files map[string]string) {
	t.Helper()
	if err := os.RemoveAll(out); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		p := filepath.Join(out, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const transcript = `{"type":"agent_start"}
{"type":"message_end","message":{"role":"user","content":"x"}}
{"type":"message_end","message":{"role":"assistant","usage":{"input":100,"output":20,"cacheRead":5,"cacheWrite":1,"totalTokens":126,"cost":{"total":0.5}}}}
not json
{"type":"message_end","message":{"role":"assistant","usage":{"input":50,"output":10,"cacheRead":0,"cacheWrite":0,"totalTokens":60,"cost":{"total":0.25}}}}
`

func TestRunStage(t *testing.T) {
	f := newFixture(t)
	var sawIn Job
	f.vm.fn = func(context.Context) error {
		b, err := os.ReadFile(filepath.Join(f.r.In, JobFile))
		if err != nil {
			t.Error(err)
		}
		if err := json.Unmarshal(b, &sawIn); err != nil {
			t.Error(err)
		}
		if p, _ := os.ReadFile(filepath.Join(f.r.In, PromptFile)); string(p) != "Make the change." {
			t.Errorf("prompt.md = %q", p)
		}
		if !isRegular(filepath.Join(f.r.In, BundleFile)) {
			t.Error("no bundle in in/")
		}
		guestOut(t, f.r.Out, map[string]string{
			PiStatusFile:                "0\n",
			TranscriptFile:              transcript,
			OutcomeFile:                 `{"status":"done","summary":"did it"}`,
			PiLogFile:                   "",
			SessionFile:                 "session-1",
			"patches/0001-first.patch":  "From a\n",
			"patches/0002-second.patch": "From b\n",
		})
		return nil
	}
	var beats atomic.Int32
	slow := f.vm.fn
	f.vm.fn = func(ctx context.Context) error {
		time.Sleep(30 * time.Millisecond)
		return slow(ctx)
	}
	res, err := f.r.RunStage(context.Background(), request(), func(any) { beats.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	if sawIn.Base != base || sawIn.BundleRef != WorkspaceRef || sawIn.Model != "factory-implementer" || sawIn.ContinueSession {
		t.Errorf("job.json = %+v", sawIn)
	}
	if res.PiFailed || res.TimedOut || len(res.Notes) != 0 {
		t.Errorf("result = %+v", res)
	}
	if res.Status != harness.ResultDone || res.Outcome == nil || res.Outcome.Summary != "did it" {
		t.Errorf("outcome = %s %+v", res.Status, res.Outcome)
	}
	if res.Usage != (harness.Usage{Messages: 2, Input: 150, Output: 30, CacheRead: 5, CacheWrite: 1, Total: 186, Cost: 0.75}) {
		t.Errorf("usage = %+v", res.Usage)
	}
	if len(res.Patches) != 2 || filepath.Base(res.Patches[0]) != "0001-first.patch" || !strings.HasPrefix(res.Patches[0], res.Dir) {
		t.Errorf("patches = %v", res.Patches)
	}
	for _, name := range []string{TranscriptFile, UsageFile, OutcomeFile, PiStatusFile} {
		if !isRegular(filepath.Join(res.Dir, name)) {
			t.Errorf("%s not collected", name)
		}
	}
	if beats.Load() == 0 {
		t.Error("no heartbeat while the VM ran")
	}
	if f.vm.events[0] != "stop" {
		t.Errorf("a leftover VM is not stopped first: %v", f.vm.events)
	}

	// The worker's next stage continues the session.
	f.vm.fn = func(context.Context) error {
		if s, _ := os.ReadFile(filepath.Join(f.r.In, SessionFile)); string(s) != "session-1" {
			t.Errorf("session.tar in in/ = %q", s)
		}
		b, _ := os.ReadFile(filepath.Join(f.r.In, JobFile))
		_ = json.Unmarshal(b, &sawIn)
		guestOut(t, f.r.Out, map[string]string{PiStatusFile: "1\n", SessionFile: "session-2"})
		return nil
	}
	req := request()
	req.Stage, req.ContinueSession = "revise", true
	res, err = f.r.RunStage(context.Background(), req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !sawIn.ContinueSession {
		t.Error("job.json does not continue the session")
	}
	if !res.PiFailed || len(res.Patches) != 0 || res.Outcome != nil || res.Status != harness.ResultInvalidOutcome {
		t.Errorf("result = %+v", res)
	}
	if s, _ := os.ReadFile(filepath.Join(f.r.State, "sessions", "run-1", "implementer.tar")); string(s) != "session-2" {
		t.Errorf("kept session = %q", s)
	}
}

func TestNoSessionYet(t *testing.T) {
	f := newFixture(t)
	var job Job
	f.vm.fn = func(context.Context) error {
		if isRegular(filepath.Join(f.r.In, SessionFile)) {
			t.Error("a session in in/ without one kept")
		}
		b, _ := os.ReadFile(filepath.Join(f.r.In, JobFile))
		_ = json.Unmarshal(b, &job)
		guestOut(t, f.r.Out, map[string]string{PiStatusFile: "0\n"})
		return nil
	}
	req := request()
	req.ContinueSession = true
	if _, err := f.r.RunStage(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	if job.ContinueSession {
		t.Error("continues a session that does not exist")
	}
}

func TestTimeLimit(t *testing.T) {
	f := newFixture(t)
	stopped := make(chan struct{})
	var once sync.Once
	f.vm.fn = func(ctx context.Context) error {
		<-ctx.Done()
		once.Do(func() { close(stopped) })
		return ctx.Err()
	}
	req := request()
	req.TimeLimit = 20 * time.Millisecond
	res, err := f.r.RunStage(context.Background(), req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || !res.PiFailed || res.Status != harness.ResultTimedOut {
		t.Errorf("result = %+v", res)
	}
	<-stopped
	if f.vm.stops < 2 {
		t.Errorf("the VM was not stopped at the limit (%d stops)", f.vm.stops)
	}
}

func TestCancelled(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.vm.fn = func(bootCtx context.Context) error {
		cancel()
		<-bootCtx.Done()
		return nil
	}
	_, err := f.r.RunStage(ctx, request(), nil)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if f.vm.stops < 2 {
		t.Errorf("the VM was not stopped on cancel (%d stops)", f.vm.stops)
	}
}

func TestRerunReplacesResults(t *testing.T) {
	f := newFixture(t)
	f.vm.fn = func(context.Context) error {
		guestOut(t, f.r.Out, map[string]string{PiStatusFile: "0\n", "patches/0001-a.patch": "From a\n"})
		return nil
	}
	res, err := f.r.RunStage(context.Background(), request(), nil)
	if err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(res.Dir, "stale")
	if err := os.WriteFile(stale, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.vm.fn = func(context.Context) error {
		guestOut(t, f.r.Out, map[string]string{PiStatusFile: "0\n"})
		return nil
	}
	res2, err := f.r.RunStage(context.Background(), request(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Dir != res.Dir || isRegular(stale) || len(res2.Patches) != 0 {
		t.Errorf("rerun left the earlier attempt's files: %+v", res2)
	}
	if isRegular(filepath.Join(res.Dir, PatchDir, "0001-a.patch")) {
		t.Error("an earlier patch survived the rerun")
	}
}

func TestUntrustedOutput(t *testing.T) {
	f := newFixture(t)
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("host secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.vm.fn = func(context.Context) error {
		guestOut(t, f.r.Out, map[string]string{
			PiStatusFile:               "0\n",
			"patches/0001-ok.patch":    "From a\n",
			"patches/../../escape":     "x",
			"patches/notes.txt":        "x",
			"patches/0002-big.patch":   strings.Repeat("x", maxPatch+1),
			"patches/0003-after.patch": "From c\n",
		})
		// The guest's symlinks are never followed.
		if err := os.Symlink(secret, filepath.Join(f.r.Out, OutcomeFile)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, filepath.Join(f.r.Out, TranscriptFile)); err != nil {
			t.Fatal(err)
		}
		return nil
	}
	res, err := f.r.RunStage(context.Background(), request(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != nil || len(res.Patches) != 0 || res.Status != harness.ResultInvalidOutcome {
		t.Errorf("result = %+v", res)
	}
	for _, name := range []string{OutcomeFile, TranscriptFile} {
		if b, err := os.ReadFile(filepath.Join(res.Dir, name)); err == nil {
			t.Errorf("%s collected through a symlink: %q", name, b)
		}
	}
	joined := strings.Join(res.Notes, "\n")
	for _, want := range []string{"notes.txt", "0002-big.patch unusable", "outcome.json"} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes lack %q:\n%s", want, joined)
		}
	}
}

func TestKeyRefused(t *testing.T) {
	f := newFixture(t)
	f.r.Key = func(context.Context) error { return errors.New("invalid_target") }
	if _, err := f.r.RunStage(context.Background(), request(), nil); err == nil || !strings.Contains(err.Error(), "invalid_target") {
		t.Errorf("err = %v", err)
	}
	if f.vm.boots != 0 {
		t.Error("booted without a key")
	}
}

func TestBadRequest(t *testing.T) {
	f := newFixture(t)
	for name, mod := range map[string]func(*StageRequest){
		"run path":   func(r *StageRequest) { r.RunID = "../x" },
		"stage":      func(r *StageRequest) { r.Stage = "" },
		"worker":     func(r *StageRequest) { r.Worker = "a/b" },
		"visit":      func(r *StageRequest) { r.Visit = 0 },
		"no limit":   func(r *StageRequest) { r.TimeLimit = 0 },
		"model":      func(r *StageRequest) { r.Model = "a b" },
		"substitute": func(r *StageRequest) { r.Substituters = []Substituter{{URL: "http://x", PublicKey: "k:AAAA"}} },
	} {
		t.Run(name, func(t *testing.T) {
			req := request()
			mod(&req)
			_, err := f.r.RunStage(context.Background(), req, nil)
			if err == nil {
				t.Fatal("accepted")
			}
			if !errors.Is(err, ErrBadRequest) {
				t.Errorf("err = %v, not ErrBadRequest", err)
			}
		})
	}
	if f.vm.boots != 0 {
		t.Error("booted for a bad request")
	}
}
