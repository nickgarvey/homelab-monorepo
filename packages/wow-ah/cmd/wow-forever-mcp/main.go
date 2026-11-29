// wow-forever-mcp is the WoW Forever MCP server (internal/forevermcp),
// behind the gateway in k8s/manifests/mcp at
// https://mcp.home.garvey.sh/wow-forever/mcp. It holds no data: it calls the
// auction API (cmd/wow-ah-api) and the game data API (packages/wow-gamedata)
// over cluster DNS.
//
// Configuration (environment):
//
//	AUCTION_API        default http://wow-ah-api.mcp-wow-ah.svc:8080
//	GAMEDATA_API       default http://wow-gamedata.wow-gamedata.svc:8080
//	API_TIMEOUT        per API request, default 2m
//	LISTEN             default [::]:8000
//	MCP_PATH           default /mcp
//	MCP_ALLOWED_HOSTS  default mcp.home.garvey.sh,localhost:*,127.0.0.1:*
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"homelab/wow-ah/internal/forevermcp"
	"homelab/wow-ah/internal/mcpserver"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("exiting", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	timeout, err := time.ParseDuration(env("API_TIMEOUT", "2m"))
	if err != nil || timeout <= 0 {
		return fmt.Errorf("API_TIMEOUT: must be a positive duration")
	}
	var hosts []string
	for _, h := range strings.Split(env("MCP_ALLOWED_HOSTS", "mcp.home.garvey.sh,localhost:*,127.0.0.1:*"), ",") {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	auction := env("AUCTION_API", "http://wow-ah-api.mcp-wow-ah.svc:8080")
	gamedata := env("GAMEDATA_API", "http://wow-gamedata.wow-gamedata.svc:8080")
	srv := forevermcp.New(forevermcp.NewFront(auction, gamedata, timeout))
	hs := &http.Server{Addr: env("LISTEN", "[::]:8000"), Handler: mcpserver.Handler(srv, env("MCP_PATH", "/mcp"), hosts),
		ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(shut)
	}()
	log.Info("serving", "addr", hs.Addr, "auction_api", auction, "gamedata_api", gamedata)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
