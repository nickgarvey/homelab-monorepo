package browsemcp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/agents/internal/browse"
)

type fakeTasks struct {
	started map[string]browse.Input
	status  Status
}

func (f *fakeTasks) Start(_ context.Context, id string, in browse.Input) error {
	f.started[id] = in
	return nil
}

func (f *fakeTasks) Wait(context.Context, string, time.Duration) (Status, error) {
	return f.status, nil
}
func (f *fakeTasks) Cancel(context.Context, string) error { return nil }

func connect(t *testing.T, tasks Tasks) *mcp.ClientSession {
	t.Helper()
	models, err := ParseModels([]string{"pi=DeepSeek V4 Flash", "qwen4-35b-a3b=Qwen4, sees images"})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(tasks, models)
	if err != nil {
		t.Fatal(err)
	}
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) (map[string]any, *mcp.CallToolResult) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	out, _ := res.StructuredContent.(map[string]any)
	return out, res
}

func TestStartAndWait(t *testing.T) {
	f := &fakeTasks{started: map[string]browse.Input{},
		status: Status{State: Running, Started: time.Now().Add(-time.Minute)}}
	cs := connect(t, f)

	out, res := call(t, cs, "start_browse_task", map[string]any{"task": "find the price", "instructions": "be brief"})
	if res.IsError {
		t.Fatalf("start: %+v", res)
	}
	id, _ := out["task_id"].(string)
	in, ok := f.started[id]
	if !ok || in.Model != "pi" || in.Instructions != "be brief" || in.Task != "find the price" {
		t.Fatalf("started %v, out %v", f.started, out)
	}
	if out["state"] != Running || !strings.Contains(out["next"].(string), "wait_browse_task") {
		t.Errorf("start out %v", out)
	}

	f.status = Status{State: Done, Result: &browse.Result{Answer: "$3", Model: "pi",
		Files: []browse.File{{Name: "prices.csv", Size: 4}},
		Fetch: []string{"aws s3 sync s3://x/ ./"}}}
	out, res = call(t, cs, "wait_browse_task", map[string]any{"task_id": id})
	if res.IsError || out["state"] != Done || out["answer"] != "$3" || !strings.Contains(out["next"].(string), "fetch commands") || len(out["fetch"].([]any)) != 1 {
		t.Errorf("wait out %v", out)
	}
}

func TestStartRefusals(t *testing.T) {
	f := &fakeTasks{started: map[string]browse.Input{}}
	cs := connect(t, f)
	for _, args := range []map[string]any{
		{"task": "x", "model": "gpt-9"},
		{"task": " "},
		{"task": "x", "timeout_minutes": 90},
	} {
		if _, res := call(t, cs, "start_browse_task", args); !res.IsError {
			t.Errorf("%v accepted", args)
		}
	}
	if _, res := call(t, cs, "wait_browse_task", map[string]any{"task_id": "../etc"}); !res.IsError {
		t.Error("bad task id accepted")
	}
	if len(f.started) != 0 {
		t.Errorf("started %v", f.started)
	}
}

func TestListModels(t *testing.T) {
	out, _ := call(t, connect(t, &fakeTasks{}), "list_models", nil)
	ms, _ := out["models"].([]any)
	if len(ms) != 2 || ms[0].(map[string]any)["id"] != "pi" {
		t.Errorf("models %v", out)
	}
}
