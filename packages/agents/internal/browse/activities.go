// Package browse runs browse tasks: one-shot pi runs in a sandbox of the
// browser agent type (agents/browser), which drives the browser-sessions MCP,
// on a model the caller picks. BrowseTask (workflow.go) makes the sandbox,
// runs pi once, collects its answer and the files it left in its outbox,
// archives them with pi's session log, and deletes the sandbox whatever
// happened. The browse MCP server (cmd/browse-mcp) starts and waits on it.
package browse

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"homelab/agents/internal/gateway"
	"homelab/agents/internal/session"
)

// Type is the agent type every browse task runs as.
const Type = "browser"

// Labels on a browse task's sandboxes. They are not agents-worker's, so the
// chat reaper leaves them alone; the BrowseTask workflow deletes them, and
// SandboxReaper's browse step deletes those whose workflow has ended.
const (
	ManagedBy = "browse-task"
	TaskLabel = "browse-task"
)

// Limits on a task.
const (
	DefaultTimeout = 15 * time.Minute
	MaxTimeout     = 30 * time.Minute
	// MaxInputBytes bounds the task and the instructions together, well
	// under the gateway's limit on an exec's command line.
	MaxInputBytes = 64 * 1024
	// MaxAnswerBytes and MaxArtifactBytes bound what goes back in the
	// result, which Temporal stores; the archive keeps everything.
	MaxAnswerBytes   = 128 * 1024
	MaxArtifactBytes = 256 * 1024
	// MaxArtifacts is the most outbox files read.
	MaxArtifacts = 50
)

// Where things are in the sandbox.
const (
	OutboxDir        = "/sandbox/outbox"
	InstructionsFile = "/sandbox/task-instructions.md"
)

// Error types the workflow and callers see.
const (
	ErrTypeInvalid  = "Invalid"
	ErrTypePiFailed = "PiFailed"
	ErrTypeTimedOut = "TimedOut"
)

var idRe = regexp.MustCompile(`^[a-z0-9]{8}$`)

// ValidID checks a task ID: 8 of [a-z0-9], so the sandbox name stays short
// and the ID is safe in a shell glob.
func ValidID(id string) error {
	if !idRe.MatchString(id) {
		return fmt.Errorf("task ID %q: want 8 of [a-z0-9]", id)
	}
	return nil
}

// WorkflowID is the BrowseTask of task id.
func WorkflowID(id string) string { return "browse/" + id }

// IDFromWorkflowID is the task ID of a BrowseTask workflow ID, or "".
func IDFromWorkflowID(wid string) string {
	id, ok := strings.CutPrefix(wid, "browse/")
	if !ok || ValidID(id) != nil {
		return ""
	}
	return id
}

// SandboxName is the sandbox of one attempt at task id: 17 characters, under
// the gateway's 19.
func SandboxName(id string, attempt int32) string {
	return fmt.Sprintf("browse-%s-%d", id, attempt%10)
}

// Input is what the caller asks for.
type Input struct {
	Task string
	// Model is a model id of the browser type's models.json (litellm's).
	Model string
	// Instructions are appended to pi's system prompt; optional.
	Instructions string
	// TimeoutSeconds bounds pi's run; 0 means DefaultTimeout.
	TimeoutSeconds int
}

func (in Input) Timeout() time.Duration {
	if in.TimeoutSeconds <= 0 {
		return DefaultTimeout
	}
	return time.Duration(in.TimeoutSeconds) * time.Second
}

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func (in Input) Validate() error {
	switch {
	case strings.TrimSpace(in.Task) == "":
		return errors.New("task is empty")
	case len(in.Task)+len(in.Instructions) > MaxInputBytes:
		return fmt.Errorf("task and instructions are over %d bytes", MaxInputBytes)
	case !modelRe.MatchString(in.Model):
		return fmt.Errorf("model %q is not a model id", in.Model)
	case in.Timeout() > MaxTimeout:
		return fmt.Errorf("timeout %s is over %s", in.Timeout(), MaxTimeout)
	}
	return nil
}

// Artifact is a file the agent left in its outbox.
type Artifact struct {
	Name string
	Size int
	// Content is the file, if it is text and fits in what is left of
	// MaxArtifactBytes; otherwise Omitted says why it is not here.
	Content string `json:",omitempty"`
	Omitted string `json:",omitempty"`
}

// Result is what a task returns.
type Result struct {
	Answer    string
	Model     string
	Artifacts []Artifact `json:",omitempty"`
	// Archive is where the session log and every outbox file were stored,
	// or why they were not.
	Archive string
}

type RunInput struct {
	ID string
	Input
}

// Activities are the browse task's. Session supplies the gateway, the
// archive, the desired state and sandbox readiness.
type Activities struct {
	Session *session.Activities
	// Client finds whether a task's workflow is still running, for
	// BrowseOrphans.
	Client client.Client
	// HeartbeatInterval is how often BrowseRun heartbeats while pi runs;
	// 10 s if zero.
	HeartbeatInterval time.Duration
}

func invalid(err error) error {
	return temporal.NewNonRetryableApplicationError(err.Error(), ErrTypeInvalid, nil)
}

// BrowseRun is one attempt at a task: it deletes any sandbox of an earlier
// attempt, makes this attempt's, runs pi in it once, and returns the answer
// and outbox, archived. It leaves the sandbox for BrowseCleanup.
func (a *Activities) BrowseRun(ctx context.Context, in RunInput) (Result, error) {
	if err := ValidID(in.ID); err != nil {
		return Result{}, invalid(err)
	}
	if err := in.Validate(); err != nil {
		return Result{}, invalid(err)
	}
	t, err := a.Session.AgentType(Type)
	if err != nil {
		return Result{}, invalid(err)
	}
	attempt := int32(1)
	if activity.IsActivity(ctx) {
		attempt = activity.GetInfo(ctx).Attempt
	}
	if attempt > 1 {
		if _, err := a.BrowseCleanup(ctx, in.ID); err != nil {
			return Result{}, err
		}
	}
	name := SandboxName(in.ID, attempt)
	g := a.Session.Gateway
	spec := session.TypeSpec(Type, t, map[string]string{ManagedByLabel: ManagedBy, TaskLabel: in.ID})
	if err := g.Create(ctx, name, spec); err != nil {
		return Result{}, fmt.Errorf("creating %s: %w", name, err)
	}
	if err := a.Session.WaitUsable(ctx, name); err != nil {
		return Result{}, fmt.Errorf("waiting for %s: %w", name, err)
	}

	argv := []string{"timeout", "-k", "15", strconv.Itoa(int(in.Timeout() / time.Second)),
		"pi", "-p", "--session-id", in.ID, "--model", "litellm/" + in.Model}
	if in.Instructions != "" {
		res, err := g.Exec(ctx, name, []string{"sh", "-c", `printf '%s\n' "$1" > "$2"`, "sh", in.Instructions, InstructionsFile})
		if err != nil {
			return Result{}, err
		}
		if res.ExitCode != 0 {
			return Result{}, fmt.Errorf("writing the instructions in %s: exit %d: %s", name, res.ExitCode, tail(res.Stderr))
		}
		argv = append(argv, "--append-system-prompt", InstructionsFile)
	}
	argv = append(argv, session.PromptArg(in.Task))

	res, err := a.execHeartbeating(ctx, name, argv)
	if err != nil {
		return Result{}, err
	}
	switch res.ExitCode {
	case 0:
	case 124, 137:
		return Result{}, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("pi did not finish within %s", in.Timeout()), ErrTypeTimedOut, nil)
	default:
		return Result{}, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("pi exited %d: %s", res.ExitCode, tail(res.Stderr)), ErrTypePiFailed, nil)
	}

	out := Result{Model: in.Model, Answer: strings.TrimSpace(string(res.Stdout))}
	if len(out.Answer) > MaxAnswerBytes {
		out.Answer = truncate(out.Answer, MaxAnswerBytes) + "\n[… the answer is cut here; the whole of it is in the archive]"
	}
	files, err := a.readOutbox(ctx, name)
	if err != nil {
		return Result{}, err
	}
	out.Artifacts = artifacts(files)
	out.Archive = a.archive(ctx, in.ID, name, res.Stdout, files)
	return out, nil
}

// outboxFile is one file of the outbox as read.
type outboxFile struct {
	Name string
	Size int
	Body []byte
}

// readOutbox reads the files directly in OutboxDir, each up to
// MaxArtifactBytes+1 bytes, at most MaxArtifacts of them.
func (a *Activities) readOutbox(ctx context.Context, name string) ([]outboxFile, error) {
	g := a.Session.Gateway
	res, err := g.Exec(ctx, name, []string{"sh", "-c",
		`cd "$1" 2>/dev/null || exit 0; find . -maxdepth 1 -type f -printf '%s\t%f\n' | sort -k2 | head -n "$2"`,
		"sh", OutboxDir, strconv.Itoa(MaxArtifacts)})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("listing %s in %s: exit %d: %s", OutboxDir, name, res.ExitCode, tail(res.Stderr))
	}
	var files []outboxFile
	for _, line := range strings.Split(strings.TrimSpace(string(res.Stdout)), "\n") {
		size, file, ok := strings.Cut(line, "\t")
		if !ok || file == "" {
			continue
		}
		n, err := strconv.Atoi(size)
		if err != nil {
			continue
		}
		body, err := g.Exec(ctx, name, []string{"head", "-c", strconv.Itoa(MaxArtifactBytes + 1), OutboxDir + "/" + file})
		if err != nil {
			return nil, err
		}
		if body.ExitCode != 0 {
			return nil, fmt.Errorf("reading %s in %s: exit %d: %s", file, name, body.ExitCode, tail(body.Stderr))
		}
		files = append(files, outboxFile{Name: file, Size: n, Body: body.Stdout})
	}
	return files, nil
}

// artifacts are the files as returned: text inline while it fits in
// MaxArtifactBytes in all, the rest named with why they are left out.
func artifacts(files []outboxFile) []Artifact {
	var out []Artifact
	left := MaxArtifactBytes
	for _, f := range files {
		art := Artifact{Name: f.Name, Size: f.Size}
		switch {
		case f.Size > len(f.Body) || f.Size > left:
			art.Omitted = "too large to return; it is in the archive"
		case !utf8.Valid(f.Body):
			art.Omitted = "not text; it is in the archive"
		default:
			art.Content = string(f.Body)
			left -= f.Size
		}
		out = append(out, art)
	}
	return out
}

// archive stores pi's session log, its whole answer and the outbox under
// browser/<id>/. It returns where, or why not: an archive that fails does
// not fail the task.
func (a *Activities) archive(ctx context.Context, id, sandbox string, answer []byte, files []outboxFile) string {
	prefix := Type + "/" + id + "/"
	var errs []error
	if err := a.Session.ArchiveSession(ctx, session.SandboxRef{
		Conversation: session.Conversation{Type: Type, Conversation: id}, Sandbox: sandbox}); err != nil {
		errs = append(errs, err)
	}
	if err := a.Session.Archive.Put(ctx, prefix+"answer.md", answer); err != nil {
		errs = append(errs, err)
	}
	for _, f := range files {
		if err := a.Session.Archive.Put(ctx, prefix+"outbox/"+f.Name, f.Body); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		activity.GetLogger(ctx).Warn("Archiving a browse task failed", "task", id, "error", err)
		return "not archived: " + err.Error()
	}
	return "agent-sessions bucket, " + prefix
}

func (a *Activities) execHeartbeating(ctx context.Context, name string, argv []string) (gateway.ExecResult, error) {
	if activity.IsActivity(ctx) {
		interval := a.HeartbeatInterval
		if interval == 0 {
			interval = 10 * time.Second
		}
		done := make(chan struct{})
		defer close(done)
		go func() {
			tick := time.NewTicker(interval)
			defer tick.Stop()
			for {
				select {
				case <-done:
					return
				case <-tick.C:
					activity.RecordHeartbeat(ctx)
				}
			}
		}()
	}
	return a.Session.Gateway.Exec(ctx, name, argv)
}

// BrowseCleanup deletes every sandbox of task id, and returns their names.
func (a *Activities) BrowseCleanup(ctx context.Context, id string) ([]string, error) {
	if err := ValidID(id); err != nil {
		return nil, invalid(err)
	}
	g := a.Session.Gateway
	sbs, err := g.List(ctx, ManagedByLabel+"="+ManagedBy+","+TaskLabel+"="+id)
	if err != nil {
		return nil, fmt.Errorf("listing the sandboxes of task %s: %w", id, err)
	}
	var deleted []string
	for _, sb := range sbs {
		if err := g.Delete(ctx, sb.Name); err != nil {
			return deleted, fmt.Errorf("deleting %s: %w", sb.Name, err)
		}
		deleted = append(deleted, sb.Name)
	}
	return deleted, nil
}

// ManagedByLabel is the gateway label that says who made a sandbox.
const ManagedByLabel = session.ManagedByLabel

func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 2000 {
		s = "…" + s[len(s)-2000:]
	}
	return s
}

// truncate cuts s to at most n bytes, on a rune boundary.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
