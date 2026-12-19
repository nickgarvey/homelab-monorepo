package heavyrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Guest is the stage attempt inside the VM. It runs as root: git and pi run
// as User, and only the hand-back to Out is done as root (virtiofs writes on
// the host with the guest's uid, and only root's maps to an owner the host
// expects).
type Guest struct {
	Run      Commands
	Git      string
	Pi       string
	NixStore string
	// In is the read-only job; Out the directory the host reads back.
	In, Out string
	// Work is User's home: the workspace, pi's config and sessions, the
	// outbox and the results.
	Work string
	User string
	// NixConf is where LoadDB writes the job's nix settings; the VM's
	// nix.conf includes it.
	NixConf string
	// Base URL of the key proxy's OpenAI API, and what pi is told about
	// the model.
	ProxyURL      string
	ContextWindow int
	MaxTokens     int
	// Env is added to pi's and git's environment (the commit identity).
	Env []string
}

// Paths in the guest the prompt may name.
const (
	// GuestRepo is the workspace.
	GuestRepo = "/work/repo"
	// GuestOutbox is where the agent writes outcome.json; outside the
	// workspace, so it is never committed.
	GuestOutbox = "/work/outbox"
)

// Limits on what the guest hands back; the worker applies its own too.
const (
	maxTranscript = 64 << 20
	maxSmall      = 1 << 20
	maxPatch      = 4 << 20
	maxPatches    = 200
	maxSession    = 64 << 20
)

// LoadDB registers the host's store paths in the guest's database and
// writes the job's nix settings, before the nix daemon starts.
func (g *Guest) LoadDB(ctx context.Context) error {
	job, err := ReadJob(g.In)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(g.NixConf), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(g.NixConf, []byte(job.NixConf()), 0o644); err != nil {
		return err
	}
	db, err := os.ReadFile(filepath.Join(g.In, StoreDBFile))
	if err != nil {
		return err
	}
	_, err = g.Run.Run(ctx, Cmd{Name: g.NixStore, Args: []string{"--load-db"}, Stdin: db})
	return err
}

// RunOnce builds the workspace from the bundle, runs pi on the prompt and
// hands back pi's transcript, session, outcome and commits. pi failing is
// reported in pi-status, not as an error: whatever it committed is still
// handed back.
func (g *Guest) RunOnce(ctx context.Context) error {
	job, err := ReadJob(g.In)
	if err != nil {
		return err
	}
	cred, err := lookup(g.User)
	if err != nil {
		return err
	}
	uid, gid := int(cred.Uid), int(cred.Gid)
	result := filepath.Join(g.Work, "result")
	piDir := filepath.Join(g.Work, ".pi")
	sessions := filepath.Join(piDir, "sessions")
	repo := filepath.Join(g.Work, "repo")
	outbox := filepath.Join(g.Work, "outbox")
	for _, d := range []string{result, filepath.Join(result, PatchDir), piDir, outbox} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
		if err := os.Chown(d, uid, gid); err != nil {
			return err
		}
	}
	if job.ContinueSession && isRegular(filepath.Join(g.In, SessionFile)) {
		if err := unpackDir(filepath.Join(g.In, SessionFile), sessions, uid, gid); err != nil {
			return fmt.Errorf("session: %w", err)
		}
	} else {
		if err := os.MkdirAll(sessions, 0o755); err != nil {
			return err
		}
		if err := os.Chown(sessions, uid, gid); err != nil {
			return err
		}
	}
	if err := g.writePiConfig(piDir, job.Model, uid, gid); err != nil {
		return err
	}
	defer g.handBack(result, outbox, sessions)

	env := append([]string{"HOME=" + g.Work}, g.Env...)
	as := func(c Cmd) ([]byte, error) {
		c.Credential, c.Env = cred, append(append([]string{}, env...), c.Env...)
		return g.Run.Run(ctx, c)
	}
	if _, err := as(Cmd{Dir: g.Work, Name: g.Git, Args: []string{"init", "--quiet", "--initial-branch", "work", repo}}); err != nil {
		return err
	}
	if _, err := as(Cmd{Dir: repo, Name: g.Git, Args: []string{"fetch", "--quiet", filepath.Join(g.In, BundleFile), job.BundleRef}}); err != nil {
		return err
	}
	if _, err := as(Cmd{Dir: repo, Name: g.Git, Args: []string{"reset", "--quiet", "--hard", job.Base}}); err != nil {
		return err
	}
	prompt, err := os.ReadFile(filepath.Join(g.In, PromptFile))
	if err != nil {
		return err
	}

	transcript, err := os.Create(filepath.Join(result, TranscriptFile))
	if err != nil {
		return err
	}
	piLog, err := os.Create(filepath.Join(result, PiLogFile))
	if err != nil {
		transcript.Close()
		return err
	}
	args := []string{"--print", "--mode", "json", "--session-dir", sessions,
		"--offline", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-mcp", "--no-themes",
		"--model", "litellm/" + job.Model}
	if job.ContinueSession {
		args = append(args, "--continue")
	}
	// The prompt goes in on stdin: Linux caps one argument at 128 KiB.
	_, piErr := as(Cmd{Dir: repo, Name: g.Pi, Stdin: prompt, Stdout: transcript, Stderr: piLog, Args: args,
		Env: []string{"PI_CODING_AGENT_DIR=" + piDir, "PI_SKIP_VERSION_CHECK=1", "PI_TELEMETRY=0",
			// The key proxy replaces it with the role's key.
			"LITELLM_KEY=added-by-the-host"}})
	status := "0"
	if piErr != nil {
		status = "1"
		fmt.Fprintf(piLog, "\npi failed: %v\n", piErr)
	}
	transcript.Close()
	piLog.Close()
	if err := os.WriteFile(filepath.Join(result, PiStatusFile), []byte(status+"\n"), 0o644); err != nil {
		return err
	}
	_, err = as(Cmd{Dir: repo, Name: g.Git, Args: []string{"format-patch", "--quiet",
		"--output-directory", filepath.Join(result, PatchDir), job.Base + "..HEAD"}})
	return err
}

// writePiConfig writes pi's models.json and settings.json: one provider,
// litellm through the key proxy, with the job's model.
func (g *Guest) writePiConfig(piDir, model string, uid, gid int) error {
	models := map[string]any{"providers": map[string]any{"litellm": map[string]any{
		"baseUrl": g.ProxyURL,
		"api":     "openai-completions",
		"apiKey":  "$LITELLM_KEY",
		"models": []map[string]any{{
			"id": model, "name": model + " (litellm)", "reasoning": false, "input": []string{"text"},
			"contextWindow": g.ContextWindow, "maxTokens": g.MaxTokens,
			"cost": map[string]int{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0},
		}},
	}}}
	settings := map[string]any{"defaultProvider": "litellm", "defaultModel": model}
	for name, v := range map[string]any{"models.json": models, "settings.json": settings} {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		p := filepath.Join(piDir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return err
		}
		if err := os.Chown(p, uid, gid); err != nil {
			return err
		}
	}
	return nil
}

// handBack copies the results to Out as root: plain files only, so nothing
// pi left (a symlink, a device) reaches the host as anything but its bytes.
func (g *Guest) handBack(result, outbox, sessions string) {
	cp := func(src, name string, limit int64) { _, _ = copyPlain(src, filepath.Join(g.Out, name), limit) }
	cp(filepath.Join(result, TranscriptFile), TranscriptFile, maxTranscript)
	cp(filepath.Join(result, PiLogFile), PiLogFile, maxSmall)
	cp(filepath.Join(result, PiStatusFile), PiStatusFile, 16)
	cp(filepath.Join(outbox, OutcomeFile), OutcomeFile, maxSmall)
	tmp := filepath.Join(g.Work, SessionFile)
	if err := packDir(sessions, tmp); err == nil {
		cp(tmp, SessionFile, maxSession)
	}
	patches := filepath.Join(g.Out, PatchDir)
	if err := os.Mkdir(patches, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return
	}
	entries, _ := os.ReadDir(filepath.Join(result, PatchDir))
	for i, e := range entries {
		if i >= maxPatches {
			break
		}
		cp(filepath.Join(result, PatchDir, e.Name()), filepath.Join(PatchDir, e.Name()), maxPatch)
	}
}

// lookup resolves a user from /etc/passwd (os/user needs cgo for anything
// beyond files).
func lookup(name string) (*syscall.Credential, error) {
	b, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 4 && f[0] == name {
			uid, err1 := strconv.ParseUint(f[2], 10, 32)
			gid, err2 := strconv.ParseUint(f[3], 10, 32)
			if err1 != nil || err2 != nil {
				return nil, fmt.Errorf("user %s: bad uid/gid", name)
			}
			return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, nil
		}
	}
	return nil, fmt.Errorf("user %s not found", name)
}
