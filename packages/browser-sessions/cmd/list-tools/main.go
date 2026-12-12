// Command list-tools runs stdio MCP servers and prints their tools as the
// JSON object browser-sessions reads (TOOLS_FILE): server name to tools.
// The nix build runs it on the servers of the session VM.
//
//	list-tools name=command[,arg...] ...
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "list-tools:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	out := map[string][]*mcp.Tool{}
	for _, a := range args {
		name, cmdline, ok := strings.Cut(a, "=")
		if !ok {
			return fmt.Errorf("argument %q is not name=command", a)
		}
		argv := strings.Split(cmdline, ",")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		cl := mcp.NewClient(&mcp.Implementation{Name: "list-tools", Version: "1"}, nil)
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stderr = os.Stderr
		cs, err := cl.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			cancel()
			return fmt.Errorf("%s: %w", name, err)
		}
		for t, err := range cs.Tools(ctx, nil) {
			if err != nil {
				cancel()
				return fmt.Errorf("%s: %w", name, err)
			}
			out[name] = append(out[name], t)
		}
		cs.Close()
		cancel()
		if len(out[name]) == 0 {
			return fmt.Errorf("%s has no tools", name)
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
