package lightrunner

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"homelab/factory/harness"
)

// StageExec is one stage run by pi in a sandbox that Begin made ready.
type StageExec struct {
	Lease Lease
	// Model is the worker's litellm alias; Thinking its reasoningLevel
	// (empty: pi's default).
	Model    string
	Thinking string
	// Session is harness.SessionFor the stage. A new sandbox has no
	// session to continue, so its stage starts fresh whatever this says.
	Session harness.Session
	// Prompt is the stage's prompt, from harness.Assemble with the
	// runner's paths (harness.LightPaths).
	Prompt string
	// TimeLimit is how long pi may run.
	TimeLimit time.Duration
	// Dir is the local directory the results are collected in; it is
	// replaced.
	Dir string
}

// StageResult is what a stage left: harness.Result (the outcome or
// invalid-outcome or timed-out, and usage), and the commits it made.
type StageResult struct {
	harness.Result
	// Dir holds the collected files: harness.OutcomeFile, TranscriptFile,
	// UsageFile, PiLogFile, PiStatusFile, and BundleFile when there are
	// new commits.
	Dir string
	// Base is the workspace's HEAD before pi ran and Head after; empty when
	// the workspace is not a repository with commits.
	Base, Head string
	// Bundle is the path of the git bundle of Base..Head (all of Head when
	// Base is empty), under Dir; empty when there are no new commits.
	Bundle string
	// Notes say what went wrong around the agent (output missing,
	// truncated).
	Notes []string `json:",omitempty"`
}

// BundleFile holds a stage's new commits in its result directory.
const BundleFile = "commits.bundle"

// Limits on what is copied out of a sandbox.
const (
	maxTranscript = 64 << 20
	maxSmall      = 1 << 20
	maxBundle     = 32 << 20
	// putChunk is how much of a file goes in one exec argument (base64);
	// Linux caps one argument at 128 KiB.
	putChunk = 64 << 10
	// killGrace is how long pi has after its time limit's TERM before KILL;
	// execGrace how much longer the exec call is given beyond that.
	killGrace = 30 * time.Second
	execGrace = 2 * time.Minute
)

func (r *Runner) paths() harness.Paths {
	if r.Paths.Workspace != "" {
		return r.Paths
	}
	return harness.LightPaths
}

// scratch is the sandbox directory the runner keeps a stage's files in
// (prompt, transcript, pi's status), next to the outbox and outside the
// workspace.
func (r *Runner) scratch() string {
	return path.Join(path.Dir(r.paths().Outbox), ".factory")
}

func (r *Runner) pi() string {
	if r.Pi != "" {
		return r.Pi
	}
	return "pi"
}

var shaRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// ExecStage runs pi on the stage in the lease's sandbox through the
// gateway's exec API and collects the outcome, transcript, usage and new
// commits into req.Dir. It is safe to rerun: a pi left running by an
// interrupted attempt is stopped first, and the outbox and req.Dir start
// empty. heartbeat, if set, is called while pi runs.
//
// The agent's failures (no outcome, a bad one, running out of time) are in
// the result; errors are the sandbox's or the gateway's.
func (r *Runner) ExecStage(ctx context.Context, req StageExec, heartbeat func(details any)) (StageResult, error) {
	sb := req.Lease.Sandbox
	if sb == "" || req.Dir == "" {
		return StageResult{}, errors.New("exec stage: a sandbox and a result directory are required")
	}
	if req.TimeLimit <= 0 {
		return StageResult{}, errors.New("exec stage: a time limit is required")
	}
	p := r.paths()
	session := req.Session
	if req.Lease.New {
		session = harness.SessionFresh
	}
	argv, err := harness.Pi{Bin: r.pi(), Model: req.Model, Thinking: req.Thinking, SessionDir: p.SessionDir, Session: session}.Argv()
	if err != nil {
		return StageResult{}, err
	}
	if err := os.RemoveAll(req.Dir); err != nil {
		return StageResult{}, err
	}
	if err := os.MkdirAll(req.Dir, 0o755); err != nil {
		return StageResult{}, err
	}
	res := StageResult{Dir: req.Dir}
	note := func(format string, args ...any) { res.Notes = append(res.Notes, fmt.Sprintf(format, args...)) }

	// Prepare: stop a leftover pi, empty the scratch directory and the
	// outbox, and record where the workspace starts.
	out, err := r.sh(ctx, sb, prepareScript, r.scratch(), p.Outbox, p.Workspace, p.SessionDir)
	if err != nil {
		return res, fmt.Errorf("prepare: %w", err)
	}
	res.Base = strings.TrimSpace(out)
	if res.Base != "" && !shaRE.MatchString(res.Base) {
		return res, fmt.Errorf("prepare: workspace HEAD %q is not a commit", res.Base)
	}
	if err := r.PutFile(ctx, sb, path.Join(r.scratch(), "prompt.md"), []byte(req.Prompt)); err != nil {
		return res, fmt.Errorf("prompt: %w", err)
	}

	timedOut, err := r.runPi(ctx, sb, req.TimeLimit, argv, heartbeat)
	if err != nil {
		return res, err
	}

	// Collect. The outcome may be up to one byte over the harness's limit,
	// so harness.Collect sees that it is too big.
	for _, f := range []struct {
		from  string
		limit int64
	}{
		{path.Join(r.scratch(), harness.PiStatusFile), 16},
		{path.Join(r.scratch(), harness.PiLogFile), maxSmall},
		{path.Join(r.scratch(), harness.TranscriptFile), maxTranscript},
		{path.Join(p.Outbox, harness.OutcomeFile), harness.MaxOutcomeBytes + 1},
	} {
		name := path.Base(f.from)
		data, whole, err := r.GetFile(ctx, sb, f.from, f.limit)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			note("no %s", name)
			continue
		case err != nil:
			return res, fmt.Errorf("collect %s: %w", name, err)
		case !whole:
			note("%s truncated at %d bytes", name, f.limit)
		}
		if err := os.WriteFile(filepath.Join(req.Dir, name), data, 0o644); err != nil {
			return res, err
		}
	}
	if err := r.collectCommits(ctx, sb, &res, note); err != nil {
		return res, fmt.Errorf("commits: %w", err)
	}
	hr, err := harness.Collect(req.Dir, timedOut)
	if err != nil {
		return res, err
	}
	res.Result = hr
	if hr.Outcome == nil && hr.Problem != "no outcome.json" {
		note("%s", hr.Problem)
	}
	return res, nil
}

// prepareScript: $1 scratch, $2 outbox, $3 workspace, $4 session dir.
// Prints the workspace's HEAD, or nothing.
const prepareScript = `
f=$1 outbox=$2 ws=$3 sessions=$4
if [ -f "$f/pi.pid" ]; then
  pid=$(cat "$f/pi.pid")
  case $pid in ''|*[!0-9]*) ;; *) kill -TERM "$pid" 2>/dev/null; sleep 1; kill -KILL "$pid" 2>/dev/null ;; esac
fi
rm -rf "$f" && mkdir -p "$f" "$outbox" "$sessions" && rm -f "$outbox/outcome.json" || exit 1
git -C "$ws" rev-parse --verify --quiet HEAD 2>/dev/null || true
`

// runScript: $1 scratch, $2 workspace, $3 time limit in seconds, $4 the
// grace after it before KILL, then pi's argv. pi's exit status goes to pi-status; 124 is timeout's for a pi that
// hit the limit.
const runScript = `
f=$1 ws=$2 limit=$3
export KILL_GRACE=$4
shift 4
cd "$ws" || exit 1
sh -c 'echo $$ > "$0/pi.pid"; l=$1; shift; exec timeout -k "$KILL_GRACE" "$l" "$@"' "$f" "$limit" "$@" \
  < "$f/prompt.md" > "$f/transcript.jsonl" 2> "$f/pi-stderr.txt"
echo $? > "$f/pi-status"
rm -f "$f/pi.pid"
`

// runPi runs pi to completion, its time limit, or ctx's end, with
// heartbeats. A pi that hit the limit is timedOut, not an error.
func (r *Runner) runPi(ctx context.Context, sb string, limit time.Duration, argv []string, heartbeat func(any)) (timedOut bool, err error) {
	secs := strconv.FormatFloat(limit.Seconds(), 'f', 3, 64)
	execCtx, cancel := context.WithTimeout(ctx, limit+killGrace+execGrace)
	defer cancel()
	type done struct {
		res ExecResult
		err error
	}
	ch := make(chan done, 1)
	start := time.Now()
	go func() {
		args := []string{"sh", "-c", runScript, "sh", r.scratch(), r.paths().Workspace, secs, strconv.Itoa(int(killGrace.Seconds())), "env"}
		args = append(append(args, harness.PiEnv()...), argv...)
		res, err := r.Gateway.Exec(execCtx, sb, args)
		ch <- done{res, err}
	}()
	every := r.HeartbeatEvery
	if every <= 0 {
		every = 30 * time.Second
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case d := <-ch:
			if d.err != nil {
				if ctx.Err() == nil && errors.Is(execCtx.Err(), context.DeadlineExceeded) {
					// The sandbox's own timeout did not end pi.
					r.stopPi(ctx, sb)
					return true, nil
				}
				return false, fmt.Errorf("run pi: %w", d.err)
			}
			if d.res.ExitCode != 0 {
				return false, fmt.Errorf("run pi: exit %d: %s", d.res.ExitCode, strings.TrimSpace(string(d.res.Stderr)))
			}
			st, _, err := r.GetFile(ctx, sb, path.Join(r.scratch(), harness.PiStatusFile), 16)
			if err == nil && strings.TrimSpace(string(st)) == "124" {
				return true, nil
			}
			return false, nil
		case <-tick.C:
			if heartbeat != nil {
				heartbeat(map[string]any{"running": time.Since(start).Round(time.Second).String()})
			}
		case <-ctx.Done():
			r.stopPi(context.WithoutCancel(ctx), sb)
			return false, ctx.Err()
		}
	}
}

// stopPi stops a pi still running in the sandbox, best effort.
func (r *Runner) stopPi(ctx context.Context, sb string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_, _ = r.sh(ctx, sb, `[ -f "$1/pi.pid" ] && kill -TERM "$(cat "$1/pi.pid")" 2>/dev/null; true`, r.scratch())
}

// commitsScript: $1 workspace, $2 base (may be empty), $3 bundle path.
// Prints HEAD, and writes the bundle when HEAD moved.
const commitsScript = `
ws=$1 base=$2 out=$3
head=$(git -C "$ws" rev-parse --verify --quiet HEAD) || exit 0
echo "$head"
[ "$head" = "$base" ] && exit 0
if [ -n "$base" ]; then
  git -C "$ws" bundle create --quiet "$out" HEAD "^$base" >&2
else
  git -C "$ws" bundle create --quiet "$out" HEAD >&2
fi
`

func (r *Runner) collectCommits(ctx context.Context, sb string, res *StageResult, note func(string, ...any)) error {
	bundle := path.Join(r.scratch(), BundleFile)
	out, err := r.sh(ctx, sb, commitsScript, r.paths().Workspace, res.Base, bundle)
	if err != nil {
		return err
	}
	res.Head = strings.TrimSpace(out)
	if res.Head == "" || res.Head == res.Base {
		return nil
	}
	if !shaRE.MatchString(res.Head) {
		return fmt.Errorf("workspace HEAD %q is not a commit", res.Head)
	}
	data, whole, err := r.GetFile(ctx, sb, bundle, maxBundle)
	if err != nil {
		return err
	}
	if !whole {
		note("commits: bundle over %d bytes; not kept", maxBundle)
		return nil
	}
	res.Bundle = filepath.Join(res.Dir, BundleFile)
	return os.WriteFile(res.Bundle, data, 0o644)
}

// sh runs a shell script in the sandbox with args as $1..., and returns its
// stdout. A non-zero exit is an error here: these are the runner's own
// steps, not the agent's.
func (r *Runner) sh(ctx context.Context, sb, script string, args ...string) (string, error) {
	res, err := r.Gateway.Exec(ctx, sb, append([]string{"sh", "-c", script, "sh"}, args...))
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("exit %d: %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	return string(res.Stdout), nil
}

// PutFile writes data to a file in the sandbox, through exec arguments (the
// gateway's exec has no stdin, and this SDK build has no file transfer).
func (r *Runner) PutFile(ctx context.Context, sb, dst string, data []byte) error {
	enc := base64.StdEncoding.EncodeToString(data)
	first := true
	for first || enc != "" {
		n := min(len(enc), putChunk)
		chunk := enc[:n]
		enc = enc[n:]
		redirect := ">>"
		if first {
			redirect = ">"
		}
		first = false
		if _, err := r.sh(ctx, sb, `printf %s "$1" | base64 -d `+redirect+` "$2"`, chunk, dst); err != nil {
			return fmt.Errorf("writing %s: %w", dst, err)
		}
	}
	return nil
}

// GetFile reads up to limit bytes of a regular file in the sandbox (not a
// symlink); whole is false when the file is longer. A missing file is
// fs.ErrNotExist.
func (r *Runner) GetFile(ctx context.Context, sb, src string, limit int64) (data []byte, whole bool, err error) {
	res, err := r.Gateway.Exec(ctx, sb, []string{"sh", "-c",
		`[ -f "$1" ] && [ ! -L "$1" ] || exit 3; head -c "$2" "$1" | base64 -w0`, "sh", src, strconv.FormatInt(limit+1, 10)})
	if err != nil {
		return nil, false, err
	}
	switch res.ExitCode {
	case 0:
	case 3:
		return nil, false, fmt.Errorf("%s: %w", src, fs.ErrNotExist)
	default:
		return nil, false, fmt.Errorf("reading %s: exit %d: %s", src, res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(string(res.Stdout)))
	if err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", src, err)
	}
	if int64(len(data)) > limit {
		return data[:limit], false, nil
	}
	return data, true, nil
}
