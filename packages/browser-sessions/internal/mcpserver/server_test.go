package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/browser-sessions/internal/session"
)

type fakeSessions struct {
	calls []string
}

func (f *fakeSessions) Regions(context.Context) ([]session.Region, error) {
	return []session.Region{{ID: "de-fra-2", Label: "Frankfurt 2", Country: "de"}}, nil
}
func (f *fakeSessions) Start(_ context.Context, region string, _ time.Duration) (session.Info, error) {
	return session.Info{ID: "abc", State: session.Ready, Region: region}, nil
}
func (f *fakeSessions) List() []session.Info { return nil }
func (f *fakeSessions) End(string) error     { return nil }
func (f *fakeSessions) Call(_ context.Context, id, server, tool string, args map[string]any) (*mcp.CallToolResult, error) {
	b, _ := json.Marshal(args)
	f.calls = append(f.calls, fmt.Sprintf("%s %s %s %s", id, server, tool, b))
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
}

const toolsJSON = `{
  "playwright": [{"name": "browser_navigate", "description": "Navigate",
    "inputSchema": {"type": "object", "properties": {"url": {"type": "string"}}, "required": ["url"]}}],
  "computer": [{"name": "screenshot", "description": "Screenshot", "inputSchema": {"type": "object"}}]
}`

func connect(t *testing.T, s Sessions, fwd Forwarded) *mcp.ClientSession {
	t.Helper()
	srv, err := New(s, fwd)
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

func TestForwardedTools(t *testing.T) {
	var fwd Forwarded
	if err := json.Unmarshal([]byte(toolsJSON), &fwd); err != nil {
		t.Fatal(err)
	}
	fs := &fakeSessions{}
	cs := connect(t, fs, fwd)
	ctx := context.Background()

	tools := map[string]*mcp.Tool{}
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools[tool.Name] = tool
	}
	for _, name := range []string{"list_regions", "start_session", "list_sessions", "end_session", "browser_navigate", "screenshot"} {
		if tools[name] == nil {
			t.Errorf("no tool %s", name)
		}
	}
	schema := tools["browser_navigate"].InputSchema.(map[string]any)
	req := fmt.Sprint(schema["required"])
	if req != "[session url]" {
		t.Errorf("required = %s", req)
	}
	if _, ok := schema["properties"].(map[string]any)["session"]; !ok {
		t.Error("no session property")
	}

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "browser_navigate",
		Arguments: map[string]any{"session": "abc", "url": "https://example.com"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	if len(fs.calls) != 1 || fs.calls[0] != `abc playwright browser_navigate {"url":"https://example.com"}` {
		t.Errorf("calls = %q", fs.calls)
	}

	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "screenshot", Arguments: map[string]any{}})
	if err == nil && !res.IsError {
		t.Error("call without a session succeeded")
	}
}

func TestDuplicateToolRefused(t *testing.T) {
	fwd := Forwarded{"computer": {{Name: "start_session", InputSchema: map[string]any{"type": "object"}}}}
	if _, err := New(&fakeSessions{}, fwd); err == nil {
		t.Error("a forwarded tool shadowed start_session")
	}
}
