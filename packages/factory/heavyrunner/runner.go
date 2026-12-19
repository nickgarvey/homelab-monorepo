package heavyrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"
)

// VM is one boot of the MicroVM: factory-heavy-vm.service, which a polkit
// rule lets the worker start and stop.
type VM interface {
	// Boot runs one boot and returns when the VM has powered off.
	Boot(ctx context.Context) error
	// Stop ends a boot, if one is running. It is safe to call at any time.
	Stop(ctx context.Context) error
}

// Source puts the workspace for a stage in a git bundle: the run branch at
// the commit the stage starts from (code in, ait nix-eWI6l.3.6).
type Source interface {
	// Bundle writes a bundle to dst holding ref, and returns ref and the
	// commit it points at.
	Bundle(ctx context.Context, req StageRequest, dst string) (ref, base string, err error)
}

// KeyCheck makes sure the role's key is at hand before the VM boots, so a
// refused key is an infrastructure fault, not a stage the agent failed.
type KeyCheck func(ctx context.Context) error

// StageRequest is one attempt at one stage visit of a run.
type StageRequest struct {
	RunID   string
	Stage   string
	Visit   int
	Attempt int
	// Worker names the factory worker (implementer); its pi session is
	// carried between its stages in a run.
	Worker string
	// Model is the worker's litellm alias.
	Model string
	// Prompt is the assembled prompt (ait nix-eWI6l.3.5).
	Prompt string
	// Repo and Ref are where the workspace comes from: a git URL or path
	// and the run branch or commit (code in, nix-eWI6l.3.6).
	Repo string
	Ref  string
	// ContinueSession has pi continue the worker's session from its last
	// stage in this run, if there is one.
	ContinueSession bool
	// TimeLimit is how long the stage may run: the time the VM gets.
	TimeLimit time.Duration
	// Substituters are added to the VM's nix (a run's cache, decision D4).
	Substituters []Substituter `json:",omitempty"`
}

// StageResult is what an attempt left. A stage the agent could not finish,
// or that ran out of time, is a result, not an error.
type StageResult struct {
	// Base is the commit the workspace started at; Patches apply on it, in
	// order (paths on the worker's host, under Dir).
	Base    string
	Patches []string `json:",omitempty"`
	// Dir holds everything collected: outcome.json, transcript.jsonl,
	// usage.json, pi-stderr.txt, patches/.
	Dir string
	// Outcome is the agent's outcome.json, if it wrote one that parses.
	Outcome json.RawMessage `json:",omitempty"`
	Usage   Usage
	// PiFailed is set when pi exited non-zero; TimedOut when the stage ran
	// out of time and the VM was stopped.
	PiFailed bool `json:",omitempty"`
	TimedOut bool `json:",omitempty"`
	// Notes say what went wrong around the agent (output missing,
	// truncated, unreadable).
	Notes []string `json:",omitempty"`
}

// Runner runs stages, one at a time, on this host's VM.
type Runner struct {
	VM     VM
	Source Source
	Key    KeyCheck
	// In is the VM's job input (shared read-only into it); Out its output
	// (made by Host for each boot).
	In, Out string
	// State keeps sessions (sessions/<run>/<worker>.tar) and results
	// (results/<run>/<stage>/<visit>/<attempt>/).
	State string
	// HeartbeatEvery is how often RunStage's heartbeat is called while
	// the VM runs.
	HeartbeatEvery time.Duration
	Now            func() time.Time

	mu sync.Mutex
}

// Limits on what the worker reads back from out/.
const (
	maxPatchTotal = 32 << 20
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ErrBadRequest marks a request no retry can fix.
var ErrBadRequest = errors.New("bad stage request")

func (r *StageRequest) check() error {
	if err := r.checkFields(); err != nil {
		return fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	return nil
}

func (r *StageRequest) checkFields() error {
	for k, v := range map[string]string{"run": r.RunID, "stage": r.Stage, "worker": r.Worker} {
		if !nameRE.MatchString(v) {
			return fmt.Errorf("%s %q: not a plain name", k, v)
		}
	}
	if r.Visit < 1 || r.Attempt < 1 {
		return errors.New("visit and attempt count from 1")
	}
	if r.TimeLimit <= 0 {
		return errors.New("a time limit is required")
	}
	if !modelRE.MatchString(r.Model) {
		return fmt.Errorf("model %q", r.Model)
	}
	return checkSubstituters(r.Substituters)
}

// ResultDir is where an attempt's results are kept.
func (r *Runner) ResultDir(req StageRequest) string {
	return filepath.Join(r.State, "results", req.RunID, req.Stage, strconv.Itoa(req.Visit), strconv.Itoa(req.Attempt))
}

func (r *Runner) sessionPath(req StageRequest) string {
	return filepath.Join(r.State, "sessions", req.RunID, req.Worker+".tar")
}

// RunStage runs one attempt. It is safe to rerun with the same request:
// every step starts from scratch, a VM an interrupted attempt left running
// is stopped first, and the result directory is replaced. heartbeat, if
// set, is called while the VM runs.
func (r *Runner) RunStage(ctx context.Context, req StageRequest, heartbeat func(details any)) (StageResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := req.check(); err != nil {
		return StageResult{}, err
	}
	if err := r.VM.Stop(ctx); err != nil {
		return StageResult{}, fmt.Errorf("stop a leftover VM: %w", err)
	}
	if r.Key != nil {
		if err := r.Key(ctx); err != nil {
			return StageResult{}, fmt.Errorf("litellm key: %w", err)
		}
	}
	job, err := r.prepare(ctx, req)
	if err != nil {
		return StageResult{}, fmt.Errorf("prepare: %w", err)
	}

	timedOut, err := r.boot(ctx, req.TimeLimit, heartbeat)
	if err != nil {
		return StageResult{}, err
	}
	res, err := r.collect(req, job)
	if err != nil {
		return StageResult{}, fmt.Errorf("collect: %w", err)
	}
	res.TimedOut = timedOut
	return res, nil
}

// prepare writes in/ afresh: job.json, prompt.md, the bundle and the
// worker's session.
func (r *Runner) prepare(ctx context.Context, req StageRequest) (*Job, error) {
	// Only the files: Host made store-db, which is replaced at boot.
	if err := os.MkdirAll(r.In, 0o755); err != nil {
		return nil, err
	}
	for _, f := range []string{JobFile, PromptFile, BundleFile, SessionFile} {
		if err := os.Remove(filepath.Join(r.In, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	ref, base, err := r.Source.Bundle(ctx, req, filepath.Join(r.In, BundleFile))
	if err != nil {
		return nil, fmt.Errorf("bundle: %w", err)
	}
	job := &Job{Base: base, BundleRef: ref, Model: req.Model, Substituters: req.Substituters}
	if req.ContinueSession {
		if _, err := copyPlain(r.sessionPath(req), filepath.Join(r.In, SessionFile), maxSession); err == nil {
			job.ContinueSession = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("session: %w", err)
		}
	}
	if err := job.Check(); err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(r.In, JobFile), b, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(r.In, PromptFile), []byte(req.Prompt), 0o644); err != nil {
		return nil, err
	}
	return job, nil
}

// boot runs the VM with heartbeats until it powers off, ctx ends or the
// time limit passes. A VM that fails is not an error here: what it left in
// out/ says what happened. Running out of time is reported, not an error.
func (r *Runner) boot(ctx context.Context, limit time.Duration, heartbeat func(any)) (timedOut bool, err error) {
	done := make(chan error, 1)
	bootCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	go func() { done <- r.VM.Boot(bootCtx) }()
	every := r.HeartbeatEvery
	if every <= 0 {
		every = 30 * time.Second
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	start := r.now()
	stop := func() {
		sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer scancel()
		_ = r.VM.Stop(sctx)
		cancel()
		<-done
	}
	for {
		select {
		case <-done:
			return false, nil
		case <-tick.C:
			if heartbeat != nil {
				heartbeat(map[string]any{"running": r.now().Sub(start).Round(time.Second).String()})
			}
		case <-deadline.C:
			stop()
			return true, nil
		case <-ctx.Done():
			stop()
			return false, ctx.Err()
		}
	}
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// collect copies what the VM left in out/ to the attempt's result
// directory, plain files only and within limits, saves pi's session for
// the worker's next stage, and reads the outcome and usage.
func (r *Runner) collect(req StageRequest, job *Job) (StageResult, error) {
	dir := r.ResultDir(req)
	if err := os.RemoveAll(dir); err != nil {
		return StageResult{}, err
	}
	if err := os.MkdirAll(filepath.Join(dir, PatchDir), 0o755); err != nil {
		return StageResult{}, err
	}
	res := StageResult{Base: job.Base, Dir: dir}
	note := func(format string, args ...any) { res.Notes = append(res.Notes, fmt.Sprintf(format, args...)) }
	get := func(name string, limit int64) bool {
		whole, err := copyPlain(filepath.Join(r.Out, name), filepath.Join(dir, name), limit)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			note("no %s", name)
			return false
		case err != nil:
			note("%s: %v", name, err)
			return false
		case !whole:
			note("%s truncated at %d bytes", name, limit)
		}
		return true
	}

	if get(PiStatusFile, 16) {
		b, _ := os.ReadFile(filepath.Join(dir, PiStatusFile))
		res.PiFailed = string(b) != "0\n"
	} else {
		res.PiFailed = true
	}
	get(PiLogFile, maxSmall)
	if get(TranscriptFile, maxTranscript) {
		u, err := sumUsage(filepath.Join(dir, TranscriptFile))
		if err != nil {
			note("usage: %v", err)
		}
		res.Usage = u
		if b, err := json.MarshalIndent(u, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(dir, UsageFile), b, 0o644)
		}
	}
	if get(OutcomeFile, maxSmall) {
		b, _ := os.ReadFile(filepath.Join(dir, OutcomeFile))
		if json.Valid(b) {
			res.Outcome = b
		} else {
			note("outcome.json is not JSON")
		}
	}
	if _, err := os.Lstat(filepath.Join(r.Out, SessionFile)); err == nil {
		if err := os.MkdirAll(filepath.Dir(r.sessionPath(req)), 0o755); err != nil {
			return res, err
		}
		tmp := r.sessionPath(req) + ".tmp"
		if whole, err := copyPlain(filepath.Join(r.Out, SessionFile), tmp, maxSession); err != nil || !whole {
			note("session not kept: %v", err)
			_ = os.Remove(tmp)
		} else if err := os.Rename(tmp, r.sessionPath(req)); err != nil {
			return res, err
		}
	}

	entries, err := os.ReadDir(filepath.Join(r.Out, PatchDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		note("patches: %v", err)
	}
	var names []string
	for _, e := range entries {
		if patchRE.MatchString(e.Name()) {
			names = append(names, e.Name())
		} else {
			note("patches: %q ignored", e.Name())
		}
	}
	sort.Strings(names)
	var total int64
	for _, n := range names {
		dst := filepath.Join(dir, PatchDir, n)
		whole, err := copyPlain(filepath.Join(r.Out, PatchDir, n), dst, maxPatch)
		if err != nil || !whole {
			// A partial series is worse than none: the commits after a
			// missing one would not apply.
			note("patches: %s unusable (%v); none kept", n, err)
			res.Patches = nil
			break
		}
		fi, _ := os.Stat(dst)
		if total += fi.Size(); total > maxPatchTotal {
			note("patches: more than %d bytes; none kept", maxPatchTotal)
			res.Patches = nil
			break
		}
		res.Patches = append(res.Patches, dst)
	}
	return res, nil
}

// format-patch's names: 0001-subject.patch.
var patchRE = regexp.MustCompile(`^[0-9]{4}-[A-Za-z0-9._-]*\.patch$`)
