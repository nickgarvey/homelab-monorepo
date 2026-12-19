package lightrunner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homelab/factory/harness"
)

// stageFixture is a Ready sandbox whose exec runs on this machine, with the
// runner's paths under a temporary directory and a fake pi that does what
// the file "mode" says.
type stageFixture struct {
	r     *Runner
	fake  *Fake
	root  string
	lease Lease
}

const fakePi = `#!/bin/sh
root=%ROOT%
printf '%s\n' "$@" > "$root/args"
env > "$root/env"
cat > "$root/stdin"
echo '{"type":"agent_start"}'
echo '{"type":"message_end","message":{"role":"assistant","usage":{"input":10,"output":2,"cacheRead":0,"cacheWrite":0,"totalTokens":12,"cost":{"total":0.01}}}}'
case $(cat "$root/mode") in
good)
  echo hi > hello.txt && git add hello.txt && git commit -q -m "add hello"
  printf '{"status":"done","summary":"Added hello.","outputs":{"files":"hello.txt"}}' > "$root/sandbox/outbox/outcome.json" ;;
no-outcome)
  echo hi > hello.txt && git add hello.txt && git commit -q -m "add hello" ;;
bad)
  printf '{"status":"finished"}' > "$root/sandbox/outbox/outcome.json" ;;
slow)
  sleep 30 ;;
fail)
  echo boom >&2; exit 3 ;;
esac
`

func newStageFixture(t *testing.T, mode string) *stageFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	paths := harness.Paths{
		Workspace:  filepath.Join(root, "sandbox", "work"),
		Outbox:     filepath.Join(root, "sandbox", "outbox"),
		SessionDir: filepath.Join(root, "sandbox", ".pi", "sessions"),
	}
	pi := filepath.Join(root, "pi")
	if err := os.WriteFile(pi, []byte(strings.ReplaceAll(fakePi, "%ROOT%", root)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mode"), []byte(mode), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.Workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = paths.Workspace
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "work")
	git("config", "user.name", "t")
	git("config", "user.email", "t@t")
	git("commit", "-q", "--allow-empty", "-m", "base")

	fake := NewFake()
	fake.ExecFunc = LocalExec
	r := &Runner{Gateway: fake, Types: StaticTypes{"factory-foreman": {Image: "img", Cmd: []string{"sleep"}}},
		Paths: paths, Pi: pi, HeartbeatEvery: 10 * time.Millisecond}
	lease, err := r.Begin(context.Background(), Stage{Run: "run-1", Worker: "foreman"})
	if err != nil {
		t.Fatal(err)
	}
	return &stageFixture{r: r, fake: fake, root: root, lease: lease}
}

func (f *stageFixture) request(t *testing.T) StageExec {
	return StageExec{Lease: Lease{Sandbox: f.lease.Sandbox}, Model: "factory-foreman", Session: harness.SessionContinue,
		Prompt: "Do the stage.\n" + strings.Repeat("x", 3*putChunk), TimeLimit: time.Minute,
		Dir: filepath.Join(t.TempDir(), "result")}
}

func TestExecStage(t *testing.T) {
	f := newStageFixture(t, "good")
	// A stale outcome from an earlier stage must not count.
	_ = os.MkdirAll(f.r.Paths.Outbox, 0o755)
	_ = os.WriteFile(filepath.Join(f.r.Paths.Outbox, harness.OutcomeFile), []byte(`{"status":"blocked","summary":"old"}`), 0o644)

	req := f.request(t)
	var beats atomic.Int32
	res, err := f.r.ExecStage(context.Background(), req, func(any) { beats.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != harness.ResultDone || res.Outcome.Summary != "Added hello." || res.Outcome.Outputs["files"] != "hello.txt" {
		t.Errorf("result = %+v", res)
	}
	if res.PiFailed || res.TimedOut || len(res.Notes) != 0 {
		t.Errorf("result = %+v", res)
	}
	if res.Usage.Messages != 1 || res.Usage.Total != 12 {
		t.Errorf("usage = %+v", res.Usage)
	}
	if stdin, _ := os.ReadFile(filepath.Join(f.root, "stdin")); string(stdin) != req.Prompt {
		t.Errorf("pi's stdin is %d bytes, want the %d-byte prompt", len(stdin), len(req.Prompt))
	}
	args, _ := os.ReadFile(filepath.Join(f.root, "args"))
	if !strings.Contains(string(args), "--model\nlitellm/factory-foreman\n") || !strings.Contains(string(args), "--continue\n") {
		t.Errorf("pi's args:\n%s", args)
	}
	if env, _ := os.ReadFile(filepath.Join(f.root, "env")); !strings.Contains(string(env), "PI_OFFLINE=1") {
		t.Error("pi's environment lacks PI_OFFLINE=1")
	}
	if res.Base == "" || res.Head == "" || res.Base == res.Head || res.Bundle == "" {
		t.Fatalf("commits: base %q head %q bundle %q", res.Base, res.Head, res.Bundle)
	}
	// The bundle holds the new commit and needs the base.
	out, err := exec.Command("git", "-C", f.r.Paths.Workspace, "bundle", "list-heads", res.Bundle).CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), res.Head) {
		t.Errorf("bundle heads: %s %v", out, err)
	}
	for _, name := range []string{harness.TranscriptFile, harness.UsageFile, harness.OutcomeFile, harness.PiStatusFile, BundleFile} {
		if _, err := os.Stat(filepath.Join(res.Dir, name)); err != nil {
			t.Errorf("%s not collected", name)
		}
	}
	if beats.Load() == 0 {
		t.Log("no heartbeat (pi finished within one tick)")
	}
}

func TestExecStageNewSandboxStartsFresh(t *testing.T) {
	f := newStageFixture(t, "good")
	req := f.request(t)
	req.Lease.New = true
	if _, err := f.r.ExecStage(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	if args, _ := os.ReadFile(filepath.Join(f.root, "args")); strings.Contains(string(args), "--continue") {
		t.Error("a new sandbox continues a session")
	}
}

func TestExecStageOutcomes(t *testing.T) {
	for _, c := range []struct {
		mode      string
		status    harness.ResultStatus
		piFailed  bool
		bundle    bool
		problem   string
		timeLimit time.Duration
	}{
		{"no-outcome", harness.ResultInvalidOutcome, false, true, "no outcome.json", 0},
		{"bad", harness.ResultInvalidOutcome, false, false, "status", 0},
		{"fail", harness.ResultInvalidOutcome, true, false, "no outcome.json", 0},
		{"slow", harness.ResultTimedOut, true, false, "no outcome.json", 300 * time.Millisecond},
	} {
		t.Run(c.mode, func(t *testing.T) {
			f := newStageFixture(t, c.mode)
			req := f.request(t)
			if c.timeLimit > 0 {
				req.TimeLimit = c.timeLimit
			}
			res, err := f.r.ExecStage(context.Background(), req, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != c.status || res.PiFailed != c.piFailed || (res.Bundle != "") != c.bundle || !strings.Contains(res.Problem, c.problem) {
				t.Errorf("result = %+v", res)
			}
			if c.mode == "slow" && !res.TimedOut {
				t.Error("not timed out")
			}
		})
	}
}

func TestExecStageGatewayFault(t *testing.T) {
	f := newStageFixture(t, "good")
	f.fake.SetPhase(f.lease.Sandbox, PhaseError)
	_, err := f.r.ExecStage(context.Background(), f.request(t), nil)
	if err == nil || !strings.Contains(err.Error(), "sandbox lost") {
		t.Errorf("err = %v", err)
	}
}

func TestGetFileLimits(t *testing.T) {
	f := newStageFixture(t, "good")
	p := filepath.Join(f.root, "data")
	if err := f.r.PutFile(context.Background(), f.lease.Sandbox, p, []byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	data, whole, err := f.r.GetFile(context.Background(), f.lease.Sandbox, p, 4)
	if err != nil || whole || string(data) != "0123" {
		t.Errorf("GetFile = %q %v %v", data, whole, err)
	}
	data, whole, err = f.r.GetFile(context.Background(), f.lease.Sandbox, p, 10)
	if err != nil || !whole || string(data) != "0123456789" {
		t.Errorf("GetFile = %q %v %v", data, whole, err)
	}
	if err := os.Symlink(p, p+".link"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.r.GetFile(context.Background(), f.lease.Sandbox, p+".link", 10); err == nil {
		t.Error("read through a symlink")
	}
	// An empty file round-trips.
	if err := f.r.PutFile(context.Background(), f.lease.Sandbox, p, nil); err != nil {
		t.Fatal(err)
	}
	if data, whole, err := f.r.GetFile(context.Background(), f.lease.Sandbox, p, 10); err != nil || !whole || len(data) != 0 {
		t.Errorf("empty GetFile = %q %v %v", data, whole, err)
	}
}
