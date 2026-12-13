package browse

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"homelab/agents/internal/archive"
	"homelab/agents/internal/desired"
	"homelab/agents/internal/gateway"
	"homelab/agents/internal/session"
)

const id = "abcd1234"

func activities(gw *gateway.Fake, arc *archive.Fake) *Activities {
	state := &desired.State{Types: map[string]desired.Type{Type: {
		Image:     desired.Image{Ref: "oci.example/browser-agent:x", Cmd: []string{"/bin/sleep", "infinity"}},
		Policy:    desired.Policy{Spec: map[string]any{"version": 1}},
		Providers: []string{"litellm", "browser-mcp"},
	}}}
	return &Activities{Session: &session.Activities{
		Gateway: gw, Archive: arc,
		State:        func() (*desired.State, error) { return state, nil },
		ReadyTimeout: time.Second,
	}, MCPReadyTimeout: time.Second, MCPRetryInterval: time.Millisecond}
}

// sandbox plays the programs BrowseRun runs; pi answers with answer and
// exits with exit. Each pi run's argv is appended to pis, followed by its
// stdin if it was given one; the turn that ends the sessions left open
// answers "ended". files holds what was written into the sandbox.
func sandbox(t *testing.T, pis *[][]string, answer string, exit int) func(string, []string) (gateway.ExecResult, error) {
	files := map[string]string{}
	return func(_ string, argv []string) (gateway.ExecResult, error) {
		if argv[0] == "sh" && strings.HasPrefix(argv[2], `exec <"$1"`) {
			stdin, ok := files[argv[4]]
			if !ok {
				t.Errorf("stdin from %s, which was not written", argv[4])
			}
			delete(files, argv[4])
			argv = append(slices.Clone(argv[5:]), stdin)
		}
		switch {
		case argv[0] == "sh" && strings.HasPrefix(argv[2], `printf '%s' "$1" >`):
			if strings.HasPrefix(argv[2], `printf '%s' "$1" >>`) {
				files[argv[5]] += argv[4]
			} else {
				files[argv[5]] = argv[4]
			}
			return gateway.ExecResult{}, nil
		case argv[0] == "true":
			return gateway.ExecResult{}, nil
		case argv[0] == "pi" && argv[1] == "mcp":
			return gateway.ExecResult{Stdout: []byte("browser  connected · 46 tools\n")}, nil
		case argv[0] == "timeout":
			*pis = append(*pis, argv)
			if strings.Contains(argv[len(argv)-1], "end_session") {
				return gateway.ExecResult{Stdout: []byte("ended\n")}, nil
			}
			return gateway.ExecResult{Stdout: []byte(answer + "\n"), ExitCode: exit}, nil
		case argv[0] == "sh" && strings.Contains(argv[2], "tar -cf"):
			return gateway.ExecResult{Stdout: outboxTar(t)}, nil
		case argv[0] == "sh" && strings.Contains(argv[2], "session file"):
			return gateway.ExecResult{Stdout: []byte(piLog)}, nil
		}
		t.Errorf("unexpected exec %q", argv)
		return gateway.ExecResult{ExitCode: 1}, nil
	}
}

func TestBrowseRun(t *testing.T) {
	gw, arc := gateway.NewFake(), archive.NewFake()
	var pis [][]string
	gw.ExecFunc = sandbox(t, &pis, "The page says hello.", 0)
	a := activities(gw, arc)

	res, err := a.BrowseRun(context.Background(), RunInput{ID: id, Input: Input{
		Task: "-read the page", Model: "qwen4-35b-a3b", Instructions: "Be brief.", TimeoutSeconds: 60}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Answer != "The page says hello." || res.Model != "qwen4-35b-a3b" {
		t.Errorf("result %+v", res)
	}
	want := []string{"timeout", "-k", "15", "60", "pi", "-p", "--session-id", id, "--model", "litellm/qwen4-35b-a3b",
		"--append-system-prompt", InstructionsFile, "-read the page"}
	if len(pis) != 2 || !slices.Equal(pis[0], want) {
		t.Fatalf("pi runs %q, want %q then the end-sessions turn", pis, want)
	}
	// open22 was left open, so a second turn in the same pi session ends it.
	wantEnd := []string{"timeout", "-k", "15", "180", "pi", "-p", "--session-id", id, "--model", "litellm/qwen4-35b-a3b",
		session.PromptArg(endSessionsPrompt)}
	if !slices.Equal(pis[1], wantEnd) {
		t.Errorf("end-sessions turn %q, want %q", pis[1], wantEnd)
	}
	if fmt.Sprint(res.Files) != "[{results.csv 4} {sub/shot.bin 3}]" {
		t.Errorf("files %+v", res.Files)
	}
	if fmt.Sprint(res.Sessions) != "[{h24js6 true} {open22 false}]" {
		t.Errorf("sessions %+v", res.Sessions)
	}
	wantFetch := []string{
		"aws --profile rgw-browse --endpoint-url https://rgw.home.garvey.sh s3 sync s3://agent-sessions/browser/" + id + "/outbox/ ./browse-" + id + "/outbox/",
		"aws --profile rgw-browse --endpoint-url https://rgw.home.garvey.sh s3 sync s3://browser-downloads/h24js6/ ./browse-" + id + "/downloads-h24js6/",
		"aws --profile rgw-browse --endpoint-url https://rgw.home.garvey.sh s3 sync s3://browser-downloads/open22/ ./browse-" + id + "/downloads-open22/",
	}
	if !slices.Equal(res.Fetch, wantFetch) {
		t.Errorf("fetch %q", res.Fetch)
	}
	if string(arc.Objects["browser/"+id+"/outbox/sub/shot.bin"]) != "\xff\xfe\x00" {
		t.Errorf("shot.bin = %q", arc.Objects["browser/"+id+"/outbox/sub/shot.bin"])
	}
	for _, key := range []string{"browser/" + id + "/browse-" + id + "-1.jsonl", "browser/" + id + "/answer.md",
		"browser/" + id + "/outbox/results.csv", "browser/" + id + "/outbox/sub/shot.bin"} {
		if _, ok := arc.Objects[key]; !ok {
			t.Errorf("not archived: %s (have %v)", key, arc.Objects)
		}
	}
	sb := gw.Sandboxes["browse-"+id+"-1"]
	if sb == nil {
		t.Fatal("no sandbox")
	}
	if sb.Spec.Labels[ManagedByLabel] != ManagedBy || sb.Spec.Labels[TaskLabel] != id ||
		sb.Spec.PodLabels[session.TypePodLabel] != Type {
		t.Errorf("spec labels %v, pod labels %v", sb.Spec.Labels, sb.Spec.PodLabels)
	}

	deleted, err := a.BrowseCleanup(context.Background(), id)
	if err != nil || len(deleted) != 1 || len(gw.Sandboxes) != 0 {
		t.Errorf("cleanup: %v %v, left %v", deleted, err, gw.Sandboxes)
	}
}

func TestBrowseRunPiFails(t *testing.T) {
	for exit, typ := range map[int]string{124: ErrTypeTimedOut, 1: ErrTypePiFailed} {
		gw := gateway.NewFake()
		var pis [][]string
		gw.ExecFunc = sandbox(t, &pis, "", exit)
		arc := archive.NewFake()
		_, err := activities(gw, arc).BrowseRun(context.Background(),
			RunInput{ID: id, Input: Input{Task: "x", Model: "pi"}})
		var app *temporal.ApplicationError
		if !errors.As(err, &app) || app.Type() != typ || !app.NonRetryable() {
			t.Errorf("exit %d: error %v, want non-retryable %s", exit, err, typ)
		}
		if len(pis) != 2 {
			t.Errorf("exit %d: pi runs %q, want the task then the end-sessions turn", exit, pis)
		}
		// What pi left is kept, and the error carries it.
		var res Result
		if app == nil || !app.HasDetails() || app.Details(&res) != nil {
			t.Fatalf("exit %d: no Result in the error's details", exit)
		}
		if fmt.Sprint(res.Files) != "[{results.csv 4} {sub/shot.bin 3}]" || fmt.Sprint(res.Sessions) != "[{h24js6 true} {open22 false}]" {
			t.Errorf("exit %d: details %+v", exit, res)
		}
		if _, ok := arc.Objects["browser/"+id+"/outbox/results.csv"]; !ok {
			t.Errorf("exit %d: outbox not uploaded", exit)
		}
	}
}

// pi without the browser tools fails the attempt as retryable, keeping what
// it left; its stderr is archived.
func TestBrowseRunWithoutBrowserTools(t *testing.T) {
	gw, arc := gateway.NewFake(), archive.NewFake()
	var pis [][]string
	run := sandbox(t, &pis, "I can't do this task: no browser tools are available.", 0)
	gw.ExecFunc = func(name string, argv []string) (gateway.ExecResult, error) {
		if argv[0] == "sh" && strings.Contains(argv[2], "session file") {
			return gateway.ExecResult{Stdout: []byte(piLogNoTools)}, nil
		}
		res, err := run(name, argv)
		if slices.Contains(argv, "timeout") {
			res.Stderr = []byte("MCP server \"browser\": connection failed")
		}
		return res, err
	}
	_, err := activities(gw, arc).BrowseRun(context.Background(), RunInput{ID: id, Input: Input{Task: "x", Model: "pi"}})
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != ErrTypeNoBrowserTools || app.NonRetryable() {
		t.Fatalf("error %v, want retryable %s", err, ErrTypeNoBrowserTools)
	}
	if _, ok := arc.Objects["browser/"+id+"/browse-"+id+"-1.stderr.txt"]; !ok {
		t.Errorf("stderr not archived: %v", arc.Objects)
	}
}

// BrowseRun starts pi only once pi reaches its MCP servers: a new
// sandbox's network can refuse the first connections.
func TestBrowseRunWaitsForMCP(t *testing.T) {
	gw := gateway.NewFake()
	var pis [][]string
	checks := 0
	run := sandbox(t, &pis, "The page says hello.", 0)
	gw.ExecFunc = func(name string, argv []string) (gateway.ExecResult, error) {
		if argv[0] == "pi" {
			checks++
			if len(pis) > 0 {
				t.Errorf("pi mcp list after pi started")
			}
			if checks < 3 {
				return gateway.ExecResult{Stdout: []byte("browser  failed: fetch failed\n"), ExitCode: 1}, nil
			}
		}
		return run(name, argv)
	}
	out, err := activities(gw, archive.NewFake()).BrowseRun(context.Background(), RunInput{ID: id, Input: Input{Task: "x", Model: "pi"}})
	if err != nil {
		t.Fatal(err)
	}
	if checks != 3 || out.Answer != "The page says hello." {
		t.Errorf("checks %d, answer %q; want 3 and the answer", checks, out.Answer)
	}
}

// pi never reaching its MCP servers fails the attempt as retryable, without
// running pi.
func TestBrowseRunMCPUnreachable(t *testing.T) {
	gw := gateway.NewFake()
	var pis [][]string
	run := sandbox(t, &pis, "x", 0)
	gw.ExecFunc = func(name string, argv []string) (gateway.ExecResult, error) {
		if argv[0] == "pi" {
			return gateway.ExecResult{Stdout: []byte("browser  failed: fetch failed\n"), ExitCode: 1}, nil
		}
		return run(name, argv)
	}
	_, err := activities(gw, archive.NewFake()).BrowseRun(context.Background(), RunInput{ID: id, Input: Input{Task: "x", Model: "pi"}})
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != ErrTypeNoBrowserTools || app.NonRetryable() {
		t.Fatalf("error %v, want retryable %s", err, ErrTypeNoBrowserTools)
	}
	if !strings.Contains(err.Error(), "fetch failed") || len(pis) != 0 {
		t.Errorf("error %v, pi runs %d; want the check's output and no pi run", err, len(pis))
	}
}

// The agent saying so is enough, whatever its log shows.
func TestBrowseRunAgentSaysNoBrowserTools(t *testing.T) {
	gw := gateway.NewFake()
	var pis [][]string
	gw.ExecFunc = sandbox(t, &pis, NoBrowserToolsAnswer+" start_session is not available.", 0)
	_, err := activities(gw, archive.NewFake()).BrowseRun(context.Background(), RunInput{ID: id, Input: Input{Task: "x", Model: "pi"}})
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != ErrTypeNoBrowserTools || app.NonRetryable() {
		t.Fatalf("error %v, want retryable %s", err, ErrTypeNoBrowserTools)
	}
}

func TestLackedBrowserTools(t *testing.T) {
	if LackedBrowserTools([]byte(piLog)) {
		t.Error("a log with browser tools")
	}
	if !LackedBrowserTools([]byte(piLogNoTools)) {
		t.Error("a log that searched in vain")
	}
	if LackedBrowserTools([]byte(`{"type":"session"}`)) {
		t.Error("a log that never searched")
	}
}

const piLogNoTools = `{"type":"session","id":"abcd1234"}
{"type":"message","message":{"role":"toolResult","toolName":"tool_search","content":[{"type":"text","text":"No matching tools found."}]}}
{"type":"message","message":{"role":"toolResult","toolName":"bash","content":[{"type":"text","text":"ok"}]}}
`

func TestInputValidate(t *testing.T) {
	for _, in := range []Input{
		{Task: " ", Model: "pi"},
		{Task: "x", Model: "pi; rm"},
		{Task: "x", Model: "pi", TimeoutSeconds: 3600},
		{Task: strings.Repeat("x", MaxInputBytes+1), Model: "pi"},
	} {
		if in.Validate() == nil {
			t.Errorf("%+v passed", in)
		}
	}
}

func TestBrowseTaskCleansUp(t *testing.T) {
	for name, run := range map[string]func(*testsuite.TestWorkflowEnvironment){
		"done": func(env *testsuite.TestWorkflowEnvironment) {
			env.OnActivity("BrowseRun", mock.Anything, mock.Anything).Return(Result{Answer: "ok"}, nil)
		},
		"failed": func(env *testsuite.TestWorkflowEnvironment) {
			env.OnActivity("BrowseRun", mock.Anything, mock.Anything).Return(Result{},
				temporal.NewNonRetryableApplicationError("pi exited 1", ErrTypePiFailed, nil))
		},
		"cancelled": func(env *testsuite.TestWorkflowEnvironment) {
			env.OnActivity("BrowseRun", mock.Anything, mock.Anything).After(time.Hour).Return(Result{}, nil)
			env.RegisterDelayedCallback(env.CancelWorkflow, time.Minute)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var s testsuite.WorkflowTestSuite
			env := s.NewTestWorkflowEnvironment()
			env.RegisterActivity(&Activities{})
			env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: WorkflowID(id)})
			cleaned := ""
			env.OnActivity("BrowseCleanup", mock.Anything, mock.Anything).Return(
				func(_ context.Context, got string) ([]string, error) { cleaned = got; return nil, nil })
			run(env)
			env.ExecuteWorkflow(BrowseTask, Input{Task: "x", Model: "pi"})
			if cleaned != id {
				t.Errorf("BrowseCleanup ran for %q", cleaned)
			}
			err := env.GetWorkflowError()
			if (name == "done") != (err == nil) {
				t.Errorf("workflow error %v", err)
			}
			var canceled *temporal.CanceledError
			if (name == "cancelled") != errors.As(err, &canceled) {
				t.Errorf("workflow error %v: cancelled is %v", err, errors.As(err, &canceled))
			}
		})
	}
}

// fakeTemporal answers DescribeWorkflowExecution from status.
type fakeTemporal struct {
	client.Client
	status map[string]enumspb.WorkflowExecutionStatus
}

func (f *fakeTemporal) DescribeWorkflowExecution(_ context.Context, wid, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	st, ok := f.status[wid]
	if !ok {
		return nil, serviceerror.NewNotFound("no workflow")
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Status: st}}, nil
}

func TestBrowseOrphans(t *testing.T) {
	gw := gateway.NewFake()
	a := activities(gw, archive.NewFake())
	a.Client = &fakeTemporal{status: map[string]enumspb.WorkflowExecutionStatus{
		WorkflowID("running1"): enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
		WorkflowID("finished"): enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED,
	}}
	for _, task := range []string{"running1", "finished", "gone1234"} {
		labels := map[string]string{ManagedByLabel: ManagedBy, TaskLabel: task}
		if err := gw.Create(context.Background(), SandboxName(task, 1), gateway.Spec{Labels: labels, Policy: map[string]any{"version": 1}}); err != nil {
			t.Fatal(err)
		}
	}
	// A chat sandbox is not the browse step's.
	if err := gw.Create(context.Background(), "chat-x-1", gateway.Spec{
		Labels: map[string]string{ManagedByLabel: session.ManagedBy}, Policy: map[string]any{"version": 1}}); err != nil {
		t.Fatal(err)
	}
	deleted, err := a.BrowseOrphans(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(deleted, []string{SandboxName("finished", 1), SandboxName("gone1234", 1)}) {
		t.Errorf("deleted %v", deleted)
	}
	if _, ok := gw.Sandboxes[SandboxName("running1", 1)]; !ok {
		t.Error("deleted the sandbox of a running task")
	}
	if _, ok := gw.Sandboxes["chat-x-1"]; !ok {
		t.Error("deleted a chat sandbox")
	}
}

// outboxTar is the outbox tar streams: two files, one in a subfolder.
func outboxTar(t *testing.T) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range []struct{ name, body string }{{"./results.csv", "a,b\n"}, {"./sub/shot.bin", "\xff\xfe\x00"}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(f.body))
	}
	_ = tw.Close()
	return buf.Bytes()
}

// piLog is a session log with two browser sessions, the first ended, and a
// failed start.
const piLog = `{"type":"session","id":"abcd1234"}
{"type":"message","message":{"role":"toolResult","toolName":"mcp__browser__start_session","content":[{"type":"text","text":"{\"id\":\"h24js6\",\"state\":\"starting\"}"}]}}
{"type":"message","message":{"role":"toolResult","toolName":"mcp__browser__wait_session","content":[{"type":"text","text":"{\"id\":\"h24js6\",\"state\":\"ready\"}"}]}}
{"type":"message","message":{"role":"toolResult","toolName":"mcp__browser__start_session","isError":true,"content":[{"type":"text","text":"already 3 sessions"}]}}
{"type":"message","message":{"role":"toolResult","toolName":"mcp__browser__end_session","content":[{"type":"text","text":"{\"ended\":\"h24js6\"}"}]}}
{"type":"message","message":{"role":"toolResult","toolName":"mcp__browser__start_session","content":[{"type":"text","text":"{\"id\":\"open22\",\"state\":\"ready\"}"}]}}
not json
`

// A task over the gateway's argument limit reaches pi whole, on stdin, and
// long instructions reach their file whole.
func TestBrowseRunLongTask(t *testing.T) {
	gw := gateway.NewFake()
	var pis [][]string
	run := sandbox(t, &pis, "done", 0)
	var instructions string
	gw.ExecFunc = func(name string, argv []string) (gateway.ExecResult, error) {
		for i, a := range argv {
			if len(a) > gateway.MaxArgBytes {
				t.Errorf("argument %d of %q... is %d bytes", i, argv[0], len(a))
			}
		}
		if argv[0] == "sh" && len(argv) == 6 && argv[5] == InstructionsFile {
			instructions += argv[4]
		}
		return run(name, argv)
	}
	task := strings.Repeat("t", 40*1024)
	in := Input{Task: task, Instructions: strings.Repeat("i", 20*1024), Model: "pi"}
	if _, err := activities(gw, archive.NewFake()).BrowseRun(context.Background(), RunInput{ID: id, Input: in}); err != nil {
		t.Fatal(err)
	}
	if len(pis) == 0 || pis[0][len(pis[0])-1] != task {
		t.Errorf("pi did not get the task whole")
	}
	if instructions != in.Instructions+"\n" {
		t.Errorf("instructions file got %d bytes, want %d", len(instructions), len(in.Instructions)+1)
	}
}
