// Package browse runs browse tasks: one-shot pi runs in a sandbox of the
// browser agent type (agents/browser), which drives the browser-sessions MCP,
// on a model the caller picks. BrowseTask (workflow.go) makes the sandbox,
// runs pi once, uploads the files it left in its outbox to RGW, archives
// its answer and pi's session log, and deletes the sandbox whatever
// happened. The browser sessions it used keep their own downloads (in
// browser-sessions' bucket); the result says how to fetch both. The browse MCP server (cmd/browse-mcp) starts and waits on it.
package browse

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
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
	// MaxAnswerBytes bounds the answer in the result, which Temporal
	// stores; the archive keeps all of it.
	MaxAnswerBytes = 128 * 1024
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

// File is a file the agent left in its outbox, now in the bucket.
type File struct {
	Name string
	Size int64
}

// BrowserSession is a browser session the agent started. Its downloads are
// kept in DownloadsBucket under its ID when it ends; Ended says whether the
// agent ended it (otherwise it ends when idle, and its downloads arrive
// then).
type BrowserSession struct {
	ID    string
	Ended bool
}

// Result is what a task returns.
type Result struct {
	Answer   string
	Model    string
	Files    []File           `json:",omitempty"`
	Sessions []BrowserSession `json:",omitempty"`
	// Fetch are the commands that copy the outbox and each session's
	// downloads to the current directory, on the LAN.
	Fetch []string `json:",omitempty"`
	// Archive is where the session log, the answer and the outbox were
	// stored, or what failed.
	Archive string
}

// Where files go, and how the user fetches them: the agent's outbox in the
// worker's bucket, the browser's downloads in browser-sessions' (its
// manifests/mcp-browser), both read with the aws profile FetchProfile.
const (
	FetchEndpoint   = "https://rgw.home.garvey.sh"
	FetchProfile    = "rgw-browse"
	DownloadsBucket = "browser-downloads"
)

type RunInput struct {
	ID string
	Input
}

// Activities are the browse task's. Session supplies the gateway, the
// archive, the desired state and sandbox readiness.
type Activities struct {
	Session *session.Activities
	// Bucket is the archive's bucket, for the fetch commands.
	Bucket string
	// Client finds whether a task's workflow is still running, for
	// BrowseOrphans.
	Client client.Client
	// HeartbeatInterval is how often BrowseRun heartbeats while pi runs or
	// the outbox uploads; 10 s if zero.
	HeartbeatInterval time.Duration
}

func invalid(err error) error {
	return temporal.NewNonRetryableApplicationError(err.Error(), ErrTypeInvalid, nil)
}

// BrowseRun is one attempt at a task: it deletes any sandbox of an earlier
// attempt, makes this attempt's, runs pi in it once, uploads the outbox,
// archives pi's log, and returns the answer and how to fetch the files. It
// leaves the sandbox for BrowseCleanup.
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

	var res gateway.ExecResult
	err = a.heartbeating(ctx, func() (err error) {
		res, err = g.Exec(ctx, name, argv)
		return err
	})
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
	prefix := Type + "/" + in.ID + "/"
	err = a.heartbeating(ctx, func() (err error) {
		out.Files, err = a.uploadOutbox(ctx, name, prefix+"outbox/")
		return err
	})
	if err != nil {
		return Result{}, fmt.Errorf("uploading the outbox: %w", err)
	}
	log, logErr := a.sessionLog(ctx, in.ID, name)
	out.Sessions = BrowserSessions(log)
	out.Fetch = a.fetch(in.ID, prefix, out)
	out.Archive = a.archive(ctx, prefix, name, res.Stdout, log, logErr)
	return out, nil
}

// uploadOutbox streams a tar of OutboxDir out of the sandbox and puts each
// regular file in the archive under prefix.
func (a *Activities) uploadOutbox(ctx context.Context, sandbox, prefix string) ([]File, error) {
	r, err := a.Session.Gateway.ExecStream(ctx, sandbox, []string{"sh", "-c",
		`[ -d "$1" ] || exit 0; cd "$1" && exec tar -cf - .`, "sh", OutboxDir})
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var files []File
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return files, fmt.Errorf("reading the outbox: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		fname := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if fname == "." || strings.HasPrefix(fname, "../") || path.IsAbs(fname) {
			continue
		}
		if err := a.Session.Archive.PutStream(ctx, prefix+fname, tr); err != nil {
			return files, fmt.Errorf("storing %s: %w", fname, err)
		}
		files = append(files, File{Name: fname, Size: hdr.Size})
	}
	code, stderr, err := r.Wait()
	if err != nil {
		return files, err
	}
	if code != 0 {
		return files, fmt.Errorf("tar exited %d: %s", code, tail(stderr))
	}
	return files, nil
}

// sessionLog reads pi's session file of the task.
func (a *Activities) sessionLog(ctx context.Context, id, sandbox string) ([]byte, error) {
	script := fmt.Sprintf(`set -- %s/*_%s.jsonl
[ "$#" -eq 1 ] && [ -f "$1" ] || { echo "want one session file, found: $*" >&2; exit 3; }
exec cat "$1"`, session.SessionDir, id)
	res, err := a.Session.Gateway.Exec(ctx, sandbox, []string{"sh", "-c", script})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("reading pi's session file: exit %d: %s", res.ExitCode, tail(res.Stderr))
	}
	return res.Stdout, nil
}

// BrowserSessions finds, in pi's session log, the browser sessions the agent
// started (start_session results) and whether it ended each (end_session
// results), in the order started.
func BrowserSessions(log []byte) []BrowserSession {
	var out []BrowserSession
	ended := map[string]bool{}
	for _, line := range bytes.Split(log, []byte("\n")) {
		var entry struct {
			Message struct {
				Role     string `json:"role"`
				ToolName string `json:"toolName"`
				IsError  bool   `json:"isError"`
				Content  []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil || entry.Message.Role != "toolResult" || entry.Message.IsError {
			continue
		}
		var res struct {
			ID    string `json:"id"`
			Ended string `json:"ended"`
		}
		for _, c := range entry.Message.Content {
			if c.Type == "text" && json.Unmarshal([]byte(c.Text), &res) == nil {
				break
			}
		}
		switch {
		case strings.HasSuffix(entry.Message.ToolName, "start_session") && sessionIDRe.MatchString(res.ID):
			if !slices.ContainsFunc(out, func(s BrowserSession) bool { return s.ID == res.ID }) {
				out = append(out, BrowserSession{ID: res.ID})
			}
		case strings.HasSuffix(entry.Message.ToolName, "end_session") && res.Ended != "":
			ended[res.Ended] = true
		}
	}
	for i := range out {
		out[i].Ended = ended[out[i].ID]
	}
	return out
}

// sessionIDRe is a browser session ID (packages/browser-sessions): it goes
// into an S3 key and a shell command.
var sessionIDRe = regexp.MustCompile(`^[a-z0-9]{1,32}$`)

// fetch is the commands that copy the task's files into ./browse-<id>/.
func (a *Activities) fetch(id, prefix string, r Result) []string {
	aws := "aws --profile " + FetchProfile + " --endpoint-url " + FetchEndpoint + " s3 sync "
	var out []string
	if len(r.Files) > 0 {
		out = append(out, aws+"s3://"+a.bucket()+"/"+prefix+"outbox/ ./browse-"+id+"/outbox/")
	}
	for _, s := range r.Sessions {
		out = append(out, aws+"s3://"+DownloadsBucket+"/"+s.ID+"/ ./browse-"+id+"/downloads-"+s.ID+"/")
	}
	return out
}

func (a *Activities) bucket() string {
	if a.Bucket == "" {
		return "agent-sessions"
	}
	return a.Bucket
}

// archive stores pi's session log and its whole answer under prefix. It
// returns where, or what failed: an archive that fails does not fail the
// task.
func (a *Activities) archive(ctx context.Context, prefix, sandbox string, answer, log []byte, logErr error) string {
	errs := []error{logErr}
	if logErr == nil {
		errs = append(errs, a.Session.Archive.Put(ctx, prefix+sandbox+".jsonl", log))
	}
	errs = append(errs, a.Session.Archive.Put(ctx, prefix+"answer.md", answer))
	if err := errors.Join(errs...); err != nil {
		if activity.IsActivity(ctx) {
			activity.GetLogger(ctx).Warn("Archiving a browse task failed", "prefix", prefix, "error", err)
		}
		return "not all archived: " + err.Error()
	}
	return "s3://" + a.bucket() + "/" + prefix
}

// heartbeating runs fn, heartbeating every HeartbeatInterval meanwhile.
func (a *Activities) heartbeating(ctx context.Context, fn func() error) error {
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
	return fn()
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
