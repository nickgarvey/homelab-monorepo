// Command browser-sessions is the browser-sessions MCP server
// (internal/mcpserver), reached through mcp-gateway at
// https://mcp.home.garvey.sh/browser/mcp. Configuration is in the
// environment; see k8s/manifests/mcp-browser/deployment.yaml.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"homelab/browser-sessions/internal/downloads"
	"homelab/browser-sessions/internal/incusvm"
	"homelab/browser-sessions/internal/linode"
	"homelab/browser-sessions/internal/mcpserver"
	"homelab/browser-sessions/internal/session"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func readFile(key string) (string, error) {
	path := os.Getenv(key)
	if path == "" {
		return "", fmt.Errorf("%s is not set", key)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)) + "\n", nil
}

func duration(key, def string) (time.Duration, error) {
	d, err := time.ParseDuration(env(key, def))
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return d, nil
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	token, err := readFile("LINODE_TOKEN_FILE")
	if err != nil {
		return err
	}
	cert, err := readFile("INCUS_CERT_FILE")
	if err != nil {
		return err
	}
	key, err := readFile("INCUS_KEY_FILE")
	if err != nil {
		return err
	}
	fwd, err := mcpserver.LoadForwarded(env("TOOLS_FILE", ""))
	if err != nil {
		return fmt.Errorf("TOOLS_FILE: %w", err)
	}
	maxSessions, err := strconv.Atoi(env("MAX_SESSIONS", "10"))
	if err != nil {
		return fmt.Errorf("MAX_SESSIONS: %w", err)
	}
	idle, err := duration("IDLE_TIMEOUT", "30m")
	if err != nil {
		return err
	}
	// What a session VM takes on lydia (keep in step with the Incus profile in
	// modules/virtualisation/incus-browser-sessions.nix) and what stays free.
	capacity := session.Capacity{Pool: env("INCUS_POOL", "default")}
	for _, c := range []struct {
		key, def string
		to       *uint64
	}{
		{"SESSION_MEMORY_GIB", "4", &capacity.SessionMemory},
		{"SESSION_DISK_GIB", "20", &capacity.SessionDisk},
		{"MEM_RESERVE_GIB", "16", &capacity.MemReserve},
		{"DISK_RESERVE_GIB", "50", &capacity.DiskReserve},
	} {
		n, err := strconv.ParseUint(env(c.key, c.def), 10, 64)
		if err != nil {
			return fmt.Errorf("%s: %w", c.key, err)
		}
		*c.to = n << 30
	}

	// Downloads are kept in RGW when RGW_ENDPOINT is set; credentials come from
	// the AWS SDK's environment (a web identity: the pod's JWT-SVID and a role).
	var store downloads.Store
	downloadsAt, downloadsOn := "", ""
	if endpoint := env("RGW_ENDPOINT", ""); endpoint != "" {
		bucket := env("DOWNLOADS_BUCKET", "browser-downloads")
		s3, err := downloads.NewS3(context.Background(), endpoint, bucket)
		if err != nil {
			return fmt.Errorf("RGW: %w", err)
		}
		ectx, cancel := context.WithTimeout(context.Background(), time.Minute)
		err = s3.Ensure(ectx, 30)
		cancel()
		if err != nil {
			return err
		}
		store, downloadsAt = s3, "s3://"+bucket
		downloadsOn = endpoint
	}

	vms, err := incusvm.Connect(env("INCUS_URL", "https://incus.home.garvey.sh:8443"), cert, key,
		env("INCUS_PROJECT", "browser-sessions"))
	if err != nil {
		return fmt.Errorf("connecting to Incus: %w", err)
	}
	mgr := session.NewManager(linode.New(strings.TrimSpace(token)), vms, session.Config{
		Tag:          "browser-sessions",
		ImagePrefix:  env("LINODE_IMAGE_PREFIX", "linode-exit"),
		Type:         env("LINODE_TYPE", "g6-nanode-1"),
		MaxSessions:  maxSessions,
		Capacity:     capacity,
		IdleTimeout:  idle,
		ReadyTimeout: 6 * time.Minute,
		OrphanGrace:  10 * time.Minute,
		IPCheckURL:   env("IP_CHECK_URL", "https://api.ipify.org"),
		Servers: map[string][]string{
			"playwright": {"/run/current-system/sw/bin/browser-mcp-playwright"},
			"computer":   {"/run/current-system/sw/bin/browser-mcp-computer"},
		},
		Downloads:    store,
		DownloadsDir: "/home/claude/Downloads",
	}, log)
	for server := range fwd {
		if server != "playwright" && server != "computer" {
			return fmt.Errorf("TOOLS_FILE has tools of unknown server %q", server)
		}
	}

	srv, err := mcpserver.New(mgr, fwd, downloadsAt, downloadsOn)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go mgr.Run(ctx, time.Minute)

	hs := &http.Server{
		Addr: env("LISTEN", "[::]:8000"),
		Handler: mcpserver.Handler(srv, env("MCP_PATH", "/mcp"),
			strings.Split(env("MCP_ALLOWED_HOSTS", "mcp.home.garvey.sh,localhost:*"), ",")),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	log.Info("listening", "addr", hs.Addr, "forwarded_servers", len(fwd))
	if err := hs.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}
