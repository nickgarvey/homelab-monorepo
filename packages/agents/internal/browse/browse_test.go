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
	}}
}

// sandbox plays the programs BrowseRun runs; pi answers with answer and
// exits with exit.
func sandbox(t *testing.T, piArgv *[]string, answer string, exit int) func(string, []string) (gateway.ExecResult, error) {
	return func(_ string, argv []string) (gateway.ExecResult, error) {
		switch {
		case argv[0] == "true":
			return gateway.ExecResult{}, nil
		case argv[0] == "timeout":
			*piArgv = argv
			return gateway.ExecResult{Stdout: []byte(answer + "\n"), ExitCode: exit}, nil
		case argv[0] == "sh" && strings.Contains(argv[2], "tar -cf"):
			return gateway.ExecResult{Stdout: outboxTar(t)}, nil
		case argv[0] == "sh" && strings.Contains(argv[2], "printf"):
			return gateway.ExecResult{}, nil
		case argv[0] == "sh" && strings.Contains(argv[2], "session file"):
			return gateway.ExecResult{Stdout: []byte(piLog)}, nil
		}
		t.Errorf("unexpected exec %q", argv)
		return gateway.ExecResult{ExitCode: 1}, nil
	}
}

func TestBrowseRun(t *testing.T) {
	gw, arc := gateway.NewFake(), archive.NewFake()
	var pi []string
	gw.ExecFunc = sandbox(t, &pi, "The page says hello.", 0)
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
		"--append-system-prompt", InstructionsFile, " -read the page"}
	if !slices.Equal(pi, want) {
		t.Errorf("pi argv %q, want %q", pi, want)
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
		var pi []string
		gw.ExecFunc = sandbox(t, &pi, "", exit)
		_, err := activities(gw, archive.NewFake()).BrowseRun(context.Background(),
			RunInput{ID: id, Input: Input{Task: "x", Model: "pi"}})
		var app *temporal.ApplicationError
		if !errors.As(err, &app) || app.Type() != typ || !app.NonRetryable() {
			t.Errorf("exit %d: error %v, want non-retryable %s", exit, err, typ)
		}
	}
}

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
