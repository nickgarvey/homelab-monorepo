// Package browsemcp is the browse MCP server: tools that run browse tasks
// (internal/browse) and wait on them. Like the browser-sessions MCP, every
// tool that waits returns within 50 s, with a "next" field saying what to
// call next, so that clients with short tool-call timeouts, and clients that
// would give up, keep going.
package browsemcp

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/agents/internal/browse"
)

// Wait is how long start_browse_task and wait_browse_task wait for a task
// to finish, kept under clients' tool-call timeouts.
const Wait = 50 * time.Second

// States a task is in.
const (
	Queued    = "queued"
	Running   = "running"
	Done      = "done"
	Failed    = "failed"
	TimedOut  = "timed_out"
	Cancelled = "cancelled"
)

// Status is what Tasks knows of a task.
type Status struct {
	State   string
	Started time.Time
	Result  *browse.Result
	Error   string
}

// Tasks runs browse tasks; Temporal implements it.
type Tasks interface {
	Start(ctx context.Context, id string, in browse.Input) error
	// Wait waits up to wait for the task to finish and returns its status.
	Wait(ctx context.Context, id string, wait time.Duration) (Status, error)
	Cancel(ctx context.Context, id string) error
}

// Model is a model tasks may run on.
type Model struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

const instructions = `Runs browsing tasks for you: a separate agent, on a model you choose, opens a
disposable Chromium (traffic exits through a Linode), does the task, and answers. Use it to
hand off browsing that would take many steps.

Files are not returned through MCP: what the agent writes and what its browser downloads (any
size, gigabytes included) go to the user's S3 on their LAN, and a finished task gives the
"fetch" commands that copy them. Show those to the user.

start_browse_task(task) starts one; it takes a few minutes, usually 2 to 10. If it returns
with state "running" or "queued", call wait_browse_task with its task_id, again each time it
returns still running, until the state is "done" (or "failed"); each call waits up to 50 s.
Do not start the same task again because it is slow. Write the task as you would for a person:
what to find or do, on which site if you know it, and what to report back. list_models has
the models; the first is the default.`

type StartIn struct {
	Task           string `json:"task" jsonschema:"what to do in the browser and what to report back, written as for a person"`
	Model          string `json:"model,omitempty" jsonschema:"model id from list_models; the first one if left out"`
	Instructions   string `json:"instructions,omitempty" jsonschema:"extra rules for the agent, added to its system prompt (style of the answer, what to avoid, which region to browse from)"`
	TimeoutMinutes int    `json:"timeout_minutes,omitempty" jsonschema:"how long the agent may run, 1 to 30; 15 if left out"`
}

type TaskIn struct {
	TaskID string `json:"task_id" jsonschema:"the task_id start_browse_task returned"`
}

type TaskOut struct {
	TaskID   string                  `json:"task_id"`
	State    string                  `json:"state"`
	Started  time.Time               `json:"started,omitzero"`
	Model    string                  `json:"model,omitempty"`
	Answer   string                  `json:"answer,omitempty"`
	Files    []browse.File           `json:"files,omitempty"`
	Sessions []browse.BrowserSession `json:"browser_sessions,omitempty"`
	Fetch    []string                `json:"fetch,omitempty"`
	Archive  string                  `json:"archive,omitempty"`
	Error    string                  `json:"error,omitempty"`
	Next     string                  `json:"next"`
}

type ModelsOut struct {
	Models []Model `json:"models"`
}

type CancelOut struct {
	Cancelled string `json:"cancelled"`
}

func boolPtr(b bool) *bool { return &b }

// New builds the server. models must not be empty; the first is the
// default.
func New(t Tasks, models []Model) (*mcp.Server, error) {
	if len(models) == 0 {
		return nil, fmt.Errorf("no models")
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "browse", Version: "1"},
		&mcp.ServerOptions{Instructions: instructions})
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}

	mcp.AddTool(srv, &mcp.Tool{Name: "list_models", Annotations: ro,
		Description: "The models a browse task can run on: id and description. The first is the default."},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, ModelsOut, error) {
			return nil, ModelsOut{Models: models}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "start_browse_task",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: boolPtr(true), DestructiveHint: boolPtr(false)},
		Description: "Start a browse task: an agent on the chosen model drives a disposable browser to do the task " +
			"and answers. Takes a few minutes. Waits up to 50 s; if the state is still \"running\" or \"queued\", " +
			"call wait_browse_task with the returned task_id until it is \"done\"."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in StartIn) (*mcp.CallToolResult, TaskOut, error) {
			model := in.Model
			if model == "" {
				model = models[0].ID
			}
			known := false
			for _, m := range models {
				known = known || m.ID == model
			}
			if !known {
				return nil, TaskOut{}, fmt.Errorf("model %q is not offered; list_models has the ones that are", model)
			}
			if in.TimeoutMinutes < 0 || time.Duration(in.TimeoutMinutes)*time.Minute > browse.MaxTimeout {
				return nil, TaskOut{}, fmt.Errorf("timeout_minutes must be 1 to %d", int(browse.MaxTimeout/time.Minute))
			}
			bi := browse.Input{Task: in.Task, Model: model, Instructions: in.Instructions, TimeoutSeconds: in.TimeoutMinutes * 60}
			if err := bi.Validate(); err != nil {
				return nil, TaskOut{}, err
			}
			id, err := newID()
			if err != nil {
				return nil, TaskOut{}, err
			}
			if err := t.Start(ctx, id, bi); err != nil {
				return nil, TaskOut{}, fmt.Errorf("starting the task: %w", err)
			}
			st, err := t.Wait(ctx, id, Wait)
			out := taskOut(id, st)
			if out.Model == "" {
				out.Model = model
			}
			return nil, out, err
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "wait_browse_task", Annotations: ro,
		Description: "Wait for a browse task: returns as soon as it is done, or after 50 s with state \"running\" " +
			"or \"queued\". Call it again, as many times as it takes, until the state is \"done\", \"failed\", " +
			"\"timed_out\" or \"cancelled\". Returns at once for a finished task."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in TaskIn) (*mcp.CallToolResult, TaskOut, error) {
			if err := browse.ValidID(in.TaskID); err != nil {
				return nil, TaskOut{}, err
			}
			st, err := t.Wait(ctx, in.TaskID, Wait)
			return nil, taskOut(in.TaskID, st), err
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "cancel_browse_task",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true), OpenWorldHint: boolPtr(false)},
		Description: "Cancel a running browse task. Its sandbox and browser are deleted; nothing it found is returned."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in TaskIn) (*mcp.CallToolResult, CancelOut, error) {
			if err := browse.ValidID(in.TaskID); err != nil {
				return nil, CancelOut{}, err
			}
			return nil, CancelOut{Cancelled: in.TaskID}, t.Cancel(ctx, in.TaskID)
		})
	return srv, nil
}

func taskOut(id string, st Status) TaskOut {
	out := TaskOut{TaskID: id, State: st.State, Started: st.Started, Error: st.Error}
	if r := st.Result; r != nil {
		out.Model, out.Answer, out.Archive = r.Model, r.Answer, r.Archive
		out.Files, out.Sessions, out.Fetch = r.Files, r.Sessions, r.Fetch
	}
	elapsed := ""
	if !st.Started.IsZero() {
		elapsed = fmt.Sprintf(" (%s so far)", time.Since(st.Started).Round(time.Second))
	}
	wait := fmt.Sprintf(" Call wait_browse_task with task_id %q: it returns as soon as the task is done. "+
		"Do not start the task again.", id)
	switch st.State {
	case Done:
		out.Next = "Done: the result is in answer"
		if len(out.Fetch) > 0 {
			out.Next += ". The files (what the agent wrote, and what its browser downloaded) are not in this result: " +
				"show the user the fetch commands, which copy them on their LAN. Browser downloads land within a minute " +
				"of the browser session ending; one the agent left open (ended false) ends when idle, up to 30 minutes later."
		} else {
			out.Next += "."
		}
	case Queued:
		out.Next = fmt.Sprintf("Task %s is waiting for a free browser%s: at most %d tasks run at once.", id, elapsed, browse.MaxRunning) + wait
	case Running:
		out.Next = fmt.Sprintf("Task %s is running%s; tasks usually take 2 to 10 minutes.", id, elapsed) + wait
	case TimedOut:
		out.Next = "The agent ran out of time. Start a new task with a narrower request or a longer timeout_minutes."
	case Cancelled:
		out.Next = "The task was cancelled."
	default:
		out.Next = "The task failed (see error). Start it again if the error looks temporary, perhaps on another model."
	}
	return out
}

const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b), nil
}

// ParseModels reads models given as "id=description".
func ParseModels(specs []string) ([]Model, error) {
	var out []Model
	for _, s := range specs {
		id, desc, ok := strings.Cut(s, "=")
		if !ok || id == "" || desc == "" {
			return nil, fmt.Errorf("model %q: want id=description", s)
		}
		if err := (browse.Input{Task: "x", Model: id}).Validate(); err != nil {
			return nil, err
		}
		out = append(out, Model{ID: id, Description: desc})
	}
	return out, nil
}

// Handler serves the MCP endpoint at mcpPath and /healthz, answering only
// requests whose Host is allowed ("host", "host:port" or "host:*"). The
// same as packages/browser-sessions/internal/mcpserver.Handler.
func Handler(srv *mcp.Server, mcpPath string, allowedHosts []string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(mcpPath, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && !hostAllowed(r.Host, allowedHosts) {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func hostAllowed(host string, allowed []string) bool {
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		h, port = host, ""
	}
	for _, a := range allowed {
		ah, ap, err := net.SplitHostPort(a)
		if err != nil {
			ah, ap = a, ""
		}
		if !strings.EqualFold(ah, h) {
			continue
		}
		if ap == "*" || ap == port {
			return true
		}
	}
	return false
}
