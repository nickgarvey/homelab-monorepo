// wow-ah-api serves the WoW Forever auction data the collector saves in the
// RGW bucket wow-ah as a read-only JSON API (internal/httpapi), the same
// queries as the MCP tools of wow-ah-mcp, for the WoW Forever MCP front end
// (k8s/manifests/mcp-wow-ah, api-*.yaml). It has no authentication of its
// own; its network policy admits only the front end and Prometheus.
//
// Configuration (environment):
//
//	BUCKET     S3 bucket (default wow-ah); endpoint and credentials from the
//	           AWS SDK's environment (the read-only role wow-ah-mcp)
//	BLOB_DIR   a local directory instead of S3 (dev runs)
//	LISTEN     the API, /healthz and /metrics, default [::]:8080
//	CACHE_MB   memory for decoded snapshots, default 384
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
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/httpapi"
	"homelab/wow-ah/internal/query"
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

	cacheMB, err := strconv.Atoi(env("CACHE_MB", "384"))
	if err != nil || cacheMB <= 0 {
		return fmt.Errorf("CACHE_MB: must be a positive number of MiB")
	}
	r := &reader.Reader{Blob: store, CacheBytes: int64(cacheMB) << 20}

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	api := &httpapi.API{Q: &query.Service{R: r}, Log: log, Metrics: httpapi.NewMetrics(reg, r)}
	mux := http.NewServeMux()
	api.Register(mux)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))

	hs := &http.Server{Addr: env("LISTEN", "[::]:8080"), Handler: mux, ReadHeaderTimeout: 10 * time.Second}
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
