package heavyrunner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestJobCheck(t *testing.T) {
	ok := Job{Base: base, BundleRef: WorkspaceRef, Model: "factory-implementer",
		Substituters: []Substituter{{URL: "https://celler.home.garvey.sh/factory-run-1", PublicKey: "factory-run-1:AAAA+/="}}}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	if got, want := ok.NixConf(), "extra-substituters = https://celler.home.garvey.sh/factory-run-1\nextra-trusted-public-keys = factory-run-1:AAAA+/=\n"; got != want {
		t.Errorf("NixConf = %q", got)
	}
	if (&Job{}).NixConf() != "" {
		t.Error("NixConf without substituters")
	}
	for name, mod := range map[string]func(*Job){
		"short base":       func(j *Job) { j.Base = "abc" },
		"ref option":       func(j *Job) { j.BundleRef = "--upload-pack=x" },
		"ref dots":         func(j *Job) { j.BundleRef = "refs/../x" },
		"model":            func(j *Job) { j.Model = "x;y" },
		"http cache":       func(j *Job) { j.Substituters[0].URL = "http://celler.home.garvey.sh/x" },
		"newline in url":   func(j *Job) { j.Substituters[0].URL = "https://a/x\nsubstituters = https://evil" },
		"newline in key":   func(j *Job) { j.Substituters[0].PublicKey = "k:AAAA\nrequire-sigs = false" },
		"key without name": func(j *Job) { j.Substituters[0].PublicKey = "AAAA" },
	} {
		j := ok
		j.Substituters = append([]Substituter{}, ok.Substituters...)
		mod(&j)
		if err := j.Check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReadJobStrict(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, JobFile), []byte(`{"base":"`+base+`","bundleRef":"refs/factory/workspace","model":"m","extra":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadJob(dir); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestPackUnpack(t *testing.T) {
	src := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(filepath.Join(src, "--work--repo--"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "--work--repo--", "s.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	tarPath := filepath.Join(t.TempDir(), "s.tar")
	if err := packDir(src, tarPath); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out")
	if err := unpackDir(tarPath, dst, -1, -1); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "--work--repo--", "s.jsonl")); string(b) != "{}\n" {
		t.Errorf("unpacked %q", b)
	}
	if _, err := os.Lstat(filepath.Join(dst, "link")); err == nil {
		t.Error("a symlink was packed")
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestGitSource(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	git(t, repo, "init", "--quiet", "--initial-branch", "main")
	if err := os.WriteFile(filepath.Join(repo, "f"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "f")
	git(t, repo, "commit", "--quiet", "-m", "one")
	first := git(t, repo, "rev-parse", "HEAD")
	git(t, repo, "checkout", "--quiet", "-b", "factory/run-1")
	git(t, repo, "commit", "--quiet", "--allow-empty", "-m", "two")
	head := git(t, repo, "rev-parse", "HEAD")

	s := GitSource{Run: Exec{}, Git: "git", Cache: filepath.Join(t.TempDir(), "cache.git")}
	for _, c := range []struct{ ref, want string }{{"refs/heads/factory/run-1", head}, {"main", first}, {first, first}} {
		dst := filepath.Join(t.TempDir(), "b.bundle")
		req := request()
		req.Repo, req.Ref = repo, c.ref
		ref, got, err := s.Bundle(context.Background(), req, dst)
		if err != nil {
			t.Fatalf("%s: %v", c.ref, err)
		}
		if ref != WorkspaceRef || got != c.want {
			t.Errorf("%s: %s %s, want %s", c.ref, ref, got, c.want)
		}
		// What the guest does with it.
		ws := t.TempDir()
		git(t, ws, "init", "--quiet", "--initial-branch", "work")
		git(t, ws, "fetch", "--quiet", dst, ref)
		git(t, ws, "reset", "--quiet", "--hard", got)
		if h := git(t, ws, "rev-parse", "HEAD"); h != c.want {
			t.Errorf("%s: workspace at %s", c.ref, h)
		}
	}
	req := request()
	req.Repo, req.Ref = repo, "--upload-pack=touch /tmp/x"
	if _, _, err := s.Bundle(context.Background(), req, filepath.Join(t.TempDir(), "b")); err == nil {
		t.Error("an option as ref was accepted")
	}
}

// fakeCommands records commands and answers systemctl show.
type fakeCommands struct {
	mu     sync.Mutex
	calls  []string
	states []string
}

func (f *fakeCommands) Run(_ context.Context, c Cmd) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c.Name+" "+strings.Join(c.Args, " "))
	switch {
	case c.Name == "nix-store":
		_, err := c.Stdout.Write([]byte("db dump"))
		return nil, err
	case len(c.Args) > 0 && c.Args[0] == "show":
		s := "inactive"
		if len(f.states) > 0 {
			s, f.states = f.states[0], f.states[1:]
		}
		return []byte(s + "\n"), nil
	}
	return nil, nil
}

func TestHost(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	overlay := filepath.Join(dir, "overlay.img")
	for _, p := range []string{in, filepath.Join(out, "old")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{JobFile, PromptFile, BundleFile} {
		if err := os.WriteFile(filepath.Join(in, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(overlay, []byte("old overlay"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmds := &fakeCommands{states: []string{"active", "active", "inactive"}}
	h := Host{Run: cmds, Systemctl: "systemctl", NixStore: "nix-store", VM: "factory-heavy",
		Overlay: overlay, In: in, Out: out, Poll: time.Millisecond}
	if err := h.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"systemctl stop microvm@factory-heavy.service",
		"nix-store --dump-db",
		"systemctl start microvm@factory-heavy.service",
		"systemctl show -P ActiveState microvm@factory-heavy.service",
		"systemctl show -P ActiveState microvm@factory-heavy.service",
		"systemctl show -P ActiveState microvm@factory-heavy.service",
	}
	if strings.Join(cmds.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s", strings.Join(cmds.calls, "\n"))
	}
	if _, err := os.Stat(overlay); !os.IsNotExist(err) {
		t.Error("the overlay was not removed")
	}
	if entries, _ := os.ReadDir(out); len(entries) != 0 {
		t.Error("out/ was not made afresh")
	}
	if b, _ := os.ReadFile(filepath.Join(in, StoreDBFile)); string(b) != "db dump" {
		t.Errorf("store-db = %q", b)
	}

	// No job, no boot.
	if err := os.Remove(filepath.Join(in, BundleFile)); err != nil {
		t.Fatal(err)
	}
	cmds.calls = nil
	if err := h.RunOnce(context.Background()); err == nil || len(cmds.calls) != 0 {
		t.Errorf("booted without a bundle: %v %v", err, cmds.calls)
	}
}

func TestHostStopsOnTimeout(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	if err := os.MkdirAll(in, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{JobFile, PromptFile, BundleFile} {
		if err := os.WriteFile(filepath.Join(in, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	states := make([]string, 1000)
	for i := range states {
		states[i] = "active"
	}
	cmds := &fakeCommands{states: states}
	h := Host{Run: cmds, Systemctl: "systemctl", NixStore: "nix-store", VM: "v",
		Overlay: filepath.Join(dir, "o"), In: in, Out: filepath.Join(dir, "out"), Poll: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := h.RunOnce(ctx); err == nil {
		t.Fatal("no error when stopped")
	}
	if last := cmds.calls[len(cmds.calls)-1]; last != "systemctl stop microvm@v.service" {
		t.Errorf("last command %q", last)
	}
}
