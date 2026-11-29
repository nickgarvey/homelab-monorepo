// wow-ah-mcp serves read-only MCP tools over the WoW Forever auction data
// the collector saves in the RGW bucket wow-ah (internal/mcpserver), behind
// the gateway in k8s/manifests/mcp at https://mcp.home.garvey.sh/wow-ah/mcp.
//
// Configuration (environment):
//
//	BUCKET             S3 bucket (default wow-ah); endpoint and credentials from the
//	                   AWS SDK's environment (the read-only role wow-ah-mcp)
//	BLOB_DIR           a local directory instead of S3 (dev runs)
//	LISTEN             default [::]:8000
//	MCP_PATH           default /mcp
//	MCP_ALLOWED_HOSTS  default mcp.home.garvey.sh,localhost:*,127.0.0.1:*
//	CACHE_MB           memory for decoded snapshots, default 384
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/mcpserver"
	"homelab/wow-ah/internal/reader"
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

	var store blob.Store
	if dir := env("BLOB_DIR", ""); dir != "" {
		store = blob.Dir(dir)
	} else {
		cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("default"))
		if err != nil {
			return fmt.Errorf("AWS config: %w", err)
		}
		store = &blob.S3{Client: s3.NewFromConfig(cfg, func(o *s3.Options) {
			o.UsePathStyle = true
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}), Bucket: env("BUCKET", "wow-ah")}
	}

	var hosts []string
	for _, h := range strings.Split(env("MCP_ALLOWED_HOSTS", "mcp.home.garvey.sh,localhost:*,127.0.0.1:*"), ",") {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	cacheMB, err := strconv.Atoi(env("CACHE_MB", "384"))
	if err != nil || cacheMB <= 0 {
		return fmt.Errorf("CACHE_MB: must be a positive number of MiB")
	}
	srv := mcpserver.New(&mcpserver.Server{R: &reader.Reader{Blob: store, CacheBytes: int64(cacheMB) << 20}})
	hs := &http.Server{Addr: env("LISTEN", "[::]:8000"), Handler: mcpserver.Handler(srv, env("MCP_PATH", "/mcp"), hosts),
		ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(shut)
	}()
	log.Info("serving", "addr", hs.Addr)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
