// Package mcpserver is the browser-sessions MCP server: tools to start, list
// and end sessions, and every tool of the MCP servers inside a session VM
// (Playwright and computer-use), each with a session argument added and
// forwarded to that session.
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/browser-sessions/internal/session"
)

const instructions = `Browsers whose traffic leaves the internet from a Linode in a region you pick.

start_session(region) creates a session: a fresh Chromium in a throwaway VM, tunnelled through a new
Linode in that region. It takes one to three minutes. If start_session returns with state
"starting", call wait_session with its id, again each time it returns still starting, until the
state is "ready"; each call waits up to 50 s. Do not end a starting session or start another
because it is slow. Every other tool takes the session id; a browser tool called on a starting
session waits for it too.

The browser tools are those of two MCP servers inside the session's VM:
- browser_* tools (Playwright) drive the page through its accessibility tree: prefer them for web pages.
- screenshot, left_click, type, key, scroll and the other computer-use tools drive the whole X11
  desktop (1280x800) by pixel coordinates: use them for anything outside the page.

End a session with end_session when done: each one costs money while it runs. Idle sessions end on
their own after a while (ends_if_idle_until in list_sessions). Nothing else in a session is kept after
it ends: no cookies, no logins.`

// Forwarded holds the tools of each MCP server in the session VM, keyed by
// server name, as tools/list returned them.
type Forwarded map[string][]*mcp.Tool

// LoadForwarded reads the tools.json that the nix build generates by asking
// each server for its tools (packages/browser-sessions/outputs.nix).
func LoadForwarded(path string) (Forwarded, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f Forwarded
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// Sessions is what the tools need from session.Manager.
type Sessions interface {
	Regions(ctx context.Context) ([]session.Region, error)
	Start(ctx context.Context, region string, wait time.Duration) (session.Info, error)
	Wait(ctx context.Context, id string, wait time.Duration) (session.Info, error)
	List() []session.Info
	End(id string) error
	Call(ctx context.Context, id, server, tool string, args map[string]any) (*mcp.CallToolResult, error)
}

type NoArgs struct{}

type StartIn struct {
	Region string `json:"region" jsonschema:"Linode region id, such as us-ord or de-fra-2; list_regions has them"`
}

type SessionIn struct {
	Session string `json:"session" jsonschema:"the session id"`
}

type RegionsOut struct {
	Regions []session.Region `json:"regions"`
}

type ListOut struct {
	Sessions []session.Info `json:"sessions"`
}

// SessionOut is a session with what to do next.
type SessionOut struct {
	session.Info
	Next string `json:"next"`
}

func sessionOut(in session.Info) SessionOut {
	if in.State == session.Ready {
		return SessionOut{Info: in, Next: fmt.Sprintf("Ready. Pass session %q to the browser tools, starting with browser_navigate. "+
			"Call end_session when done.", in.ID)}
	}
	return SessionOut{Info: in, Next: stillStarting(in)}
}

func stillStarting(in session.Info) string {
	return fmt.Sprintf("Session %s is still starting (%s so far; starting normally takes 1 to 3 minutes). "+
		"Call wait_session with session %q: it returns as soon as the session is ready. "+
		"Do not end this session or start another.", in.ID, time.Since(in.Created).Round(time.Second), in.ID)
}

type EndOut struct {
	Ended string `json:"ended"`
	// Downloads is where the session's downloads are being stored.
	Downloads string `json:"downloads,omitempty"`
}

func boolPtr(b bool) *bool { return &b }

// startWait is how long start_session, wait_session and the browser tools
// wait for a starting session to be ready, kept under clients' tool-call
// timeouts.
const startWait = 50 * time.Second

// New builds the server.
// downloadsAt, if not empty, is the bucket session downloads are kept in, as
// <downloadsAt>/<session>/, on the S3 endpoint downloadsOn.
func New(s Sessions, fwd Forwarded, downloadsAt, downloadsOn string) (*mcp.Server, error) {
	instr := instructions
	if downloadsAt != "" {
		instr += "\n\nFiles the browser downloads (to /home/claude/Downloads in the VM, where Playwright's downloads go too)\n" +
			"are kept when the session ends, at " + downloadsAt + "/<session id>/ (S3 at " + downloadsOn + ", on the user's LAN),\n" +
			"for 30 days; end_session says where."
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "browser-sessions", Version: "1"},
		&mcp.ServerOptions{Instructions: instr})

	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}
	mcp.AddTool(srv, &mcp.Tool{Name: "list_regions", Annotations: ro,
		Description: "The Linode regions a session can exit in: id, label (city) and country."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ NoArgs) (*mcp.CallToolResult, RegionsOut, error) {
			r, err := s.Regions(ctx)
			return nil, RegionsOut{Regions: r}, err
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "start_session",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: boolPtr(true), DestructiveHint: boolPtr(false)},
		Description: "Start a browser session exiting in region. Creates a Linode there (billed while it runs) " +
			"and a fresh browser VM. Starting takes 1 to 3 minutes. Waits up to 50 s; if the state is still \"starting\", " +
			"call wait_session with the returned id until it is \"ready\"."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in StartIn) (*mcp.CallToolResult, SessionOut, error) {
			info, err := s.Start(ctx, in.Region, startWait)
			return nil, sessionOut(info), err
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "wait_session", Annotations: ro,
		Description: "Wait for a starting session to be ready: returns as soon as it is, or after 50 s with state " +
			"\"starting\". Call it again, as many times as it takes, until the state is \"ready\"; starting normally takes " +
			"1 to 3 minutes and is not stuck before 6. Returns at once for a ready session."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SessionIn) (*mcp.CallToolResult, SessionOut, error) {
			info, err := s.Wait(ctx, in.Session, startWait)
			return nil, sessionOut(info), err
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "list_sessions", Annotations: ro,
		Description: "Every session: id, state (starting, ready), region, exit IP, and when it ends if left idle."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ NoArgs) (*mcp.CallToolResult, ListOut, error) {
			return nil, ListOut{Sessions: s.List()}, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "end_session",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true), OpenWorldHint: boolPtr(false)},
		Description: "End a session: delete its browser VM and its Linode. Its downloads are kept (see downloads in the result); nothing else is."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SessionIn) (*mcp.CallToolResult, EndOut, error) {
			out := EndOut{Ended: in.Session}
			if downloadsAt != "" {
				out.Downloads = downloadsAt + "/" + in.Session + "/ on " + downloadsOn +
					" (stored within a minute or so; nothing there if nothing was downloaded)"
			}
			return nil, out, s.End(in.Session)
		})

	own := map[string]bool{"list_regions": true, "start_session": true, "wait_session": true, "list_sessions": true, "end_session": true}
	for server, tools := range fwd {
		for _, t := range tools {
			if own[t.Name] {
				return nil, fmt.Errorf("tool %s of %s is defined twice", t.Name, server)
			}
			own[t.Name] = true
			ft, err := withSession(t)
			if err != nil {
				return nil, fmt.Errorf("tool %s of %s: %w", t.Name, server, err)
			}
			srv.AddTool(ft, forward(s, server, t.Name))
		}
	}
	return srv, nil
}

// withSession copies a tool, adding a required string property "session"
// to its input schema.
func withSession(t *mcp.Tool) (*mcp.Tool, error) {
	b, err := json.Marshal(t.InputSchema)
	if err != nil {
		return nil, err
	}
	schema := map[string]any{}
	if string(b) != "null" {
		if err := json.Unmarshal(b, &schema); err != nil {
			return nil, err
		}
	}
	schema["type"] = "object"
	props, _ := schema["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
	}
	if _, clash := props["session"]; clash {
		return nil, fmt.Errorf("already has a session argument")
	}
	props["session"] = map[string]any{"type": "string", "description": "The session id from start_session."}
	schema["properties"] = props
	req, _ := schema["required"].([]any)
	schema["required"] = append([]any{"session"}, req...)

	ft := *t
	ft.InputSchema = schema
	// The servers' output schemas describe results that pass through as
	// they are, so they stay.
	return &ft, nil
}

func errorResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}

func forward(s Sessions, server, tool string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := map[string]any{}
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return errorResult(fmt.Errorf("arguments: %w", err)), nil
			}
		}
		id, _ := args["session"].(string)
		if id == "" {
			return errorResult(fmt.Errorf("session is required: the id start_session returned")), nil
		}
		delete(args, "session")
		info, err := s.Wait(ctx, id, startWait)
		if err != nil {
			return errorResult(err), nil
		}
		if info.State != session.Ready {
			return errorResult(fmt.Errorf("%s Then call %s again.", stillStarting(info), tool)), nil
		}
		res, err := s.Call(ctx, id, server, tool, args)
		if err != nil {
			return errorResult(err), nil
		}
		return res, nil
	}
}

// Handler serves the MCP endpoint at mcpPath and /healthz, answering only
// requests whose Host is allowed ("host", "host:port" or "host:*"). The
// same as packages/wow-ah/internal/mcpserver.Handler.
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
