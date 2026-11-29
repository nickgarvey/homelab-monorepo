// wow-gamedata keeps forever-db's WoW Forever game database
// (github.com/foreverfraddons/forever-db, release "latest") in the RGW bucket
// wow-gamedata (or a local directory, for dev): every release as published,
// and each one decoded into Parquet tables once it passes the sanity gate.
// See internal/syncer for the bucket layout.
//
// Configuration (environment):
//
//	BUCKET          S3 bucket (default wow-gamedata); the endpoint and credentials
//	                come from the AWS SDK's environment (AWS_ENDPOINT_URL_S3,
//	                AWS_WEB_IDENTITY_TOKEN_FILE, AWS_ROLE_ARN, ...)
//	BLOB_DIR        a local directory instead of S3 (dev runs)
//	REPO            the GitHub repository (default foreverfraddons/forever-db)
//	CHECK_INTERVAL  how often to HEAD the release asset (default 15m)
//	API_INTERVAL    how often to read the release from the GitHub API even when the
//	                asset has not moved (default 6h)
//	LISTEN          /healthz and /metrics, default [::]:8080
//
// Flags:
//
//	-once           run one check, print status.json's state, and exit (non-zero on error)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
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

	"homelab/wow-gamedata/internal/blob"
	"homelab/wow-gamedata/internal/github"
	"homelab/wow-gamedata/internal/syncer"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	once := flag.Bool("once", false, "run one check and exit")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(log, *once); err != nil {
		log.Error("exiting", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, once bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	interval, err := time.ParseDuration(env("CHECK_INTERVAL", "15m"))
	if err != nil || interval <= 0 {
		return fmt.Errorf("CHECK_INTERVAL: must be a positive duration")
	}
	apiInterval, err := time.ParseDuration(env("API_INTERVAL", "6h"))
	if err != nil || apiInterval <= 0 {
		return fmt.Errorf("API_INTERVAL: must be a positive duration")
	}
	store, err := blobStore(ctx)
	if err != nil {
		return err
	}

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	metrics := syncer.NewMetrics(reg)

	gh := github.New(env("REPO", "foreverfraddons/forever-db"))
	gh.OnResponse = func(call string, code int) { metrics.Requests.WithLabelValues(call, strconv.Itoa(code)).Inc() }
	gh.OnRateLimit = func(n int) { metrics.RateLimit.Set(float64(n)) }

	s := &syncer.Syncer{GitHub: gh, Blob: store, Log: log, Metrics: metrics, APIInterval: apiInterval}
	if err := s.Load(ctx); err != nil {
		return err
	}

	if once {
		err := s.Check(ctx)
		st := s.Status()
		st.Tables = nil // the counts are in current.json
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(b))
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	srv := &http.Server{Addr: env("LISTEN", "[::]:8080"), Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http", "error", err)
			stop()
		}
	}()

	log.Info("syncing", "repo", gh.Repo, "interval", interval, "api_interval", apiInterval)
	s.Run(ctx, interval)

	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shut)
}

func blobStore(ctx context.Context) (blob.Store, error) {
	if dir := env("BLOB_DIR", ""); dir != "" {
		return blob.Dir(dir), nil
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("default"))
	if err != nil {
		return nil, fmt.Errorf("AWS config: %w", err)
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.UsePathStyle = true
		// Checksums only when an operation requires one, as every RGW client
		// here does (k8s/manifests/pages/README.md sets the same).
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return &blob.S3{Client: client, Bucket: env("BUCKET", "wow-gamedata")}, nil
}
