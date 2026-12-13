// browse-mcp is the browse MCP server (internal/browsemcp): it starts
// BrowseTask workflows in Temporal namespace agents, which agents-worker
// runs, and waits on them. It logs in to Temporal with its X.509-SVID
// (k8s/manifests/mcp-browse). It has no authentication of its own: the MCP
// gateway checks tokens, and only the gateway may reach it.
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"homelab/agents/internal/browsemcp"
	"homelab/agents/internal/temporalconn"
)

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

func main() {
	var (
		tc     temporalconn.Config
		listen string
		hosts  string
		models list
	)
	tc.Flags(flag.CommandLine)
	flag.StringVar(&listen, "listen", ":8000", "Address of the MCP endpoint (/mcp) and /healthz")
	flag.StringVar(&hosts, "allowed-hosts", "mcp.home.garvey.sh,localhost:*,127.0.0.1:*", "Host headers answered, comma-separated (host, host:port or host:*)")
	flag.Var(&models, "model", "A model tasks may run on, as id=description (repeat; the first is the default). "+
		"The ids must be in agents/browser/models.json and allowed by the browser type's litellm key.")
	flag.Parse()
	if err := run(&tc, listen, strings.Split(hosts, ","), models); err != nil {
		fmt.Fprintln(os.Stderr, "browse-mcp:", err)
		os.Exit(1)
	}
}

func run(tc *temporalconn.Config, listen string, hosts []string, specs []string) error {
	models, err := browsemcp.ParseModels(specs)
	if err != nil {
		return err
	}
	c, err := tc.Dial()
	if err != nil {
		return fmt.Errorf("temporal: %w", err)
	}
	defer c.Close()
	srv, err := browsemcp.New(&browsemcp.Temporal{Client: c}, models)
	if err != nil {
		return err
	}
	hs := &http.Server{
		Addr:              listen,
		Handler:           browsemcp.Handler(srv, "/mcp", hosts),
		ReadHeaderTimeout: 10 * time.Second,
	}
	slog.Info("listening", "addr", listen, "models", len(models))
	return hs.ListenAndServe()
}
