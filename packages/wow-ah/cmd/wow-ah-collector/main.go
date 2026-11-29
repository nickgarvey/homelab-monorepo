// wow-ah-collector saves every WoW Forever auction house snapshot of a
// region, every listed item's details and every crafting recipe into the
// RGW bucket wow-ah (or a local directory, for dev), counting every
// Battle.net request against the budget shared through Valkey. See
// internal/collector and k8s/manifests/mcp-wow-ah.
//
// Configuration (environment):
//
//	BUCKET                 S3 bucket (default wow-ah); the endpoint and credentials
//	                       come from the AWS SDK's environment (AWS_ENDPOINT_URL_S3,
//	                       AWS_WEB_IDENTITY_TOKEN_FILE, AWS_ROLE_ARN, ...)
//	BLOB_DIR               a local directory instead of S3 (dev runs)
//	BNET_REGION            default us
//	BNET_SECRETS_DIR       holds CLIENT_ID and CLIENT_SECRET (default /run/secrets/battlenet)
//	BNET_CLIENT_ID_FILE    overrides <BNET_SECRETS_DIR>/CLIENT_ID
//	BNET_CLIENT_SECRET_FILE  overrides <BNET_SECRETS_DIR>/CLIENT_SECRET
//	VALKEY_ADDRS           comma-separated host:port of any Valkey node (required)
//	VALKEY_USERNAME        default wow-ah
//	VALKEY_PASSWORD_FILE   default /run/secrets/valkey/password
//	VALKEY_SOURCE_IP       local address to dial Valkey from (talos: 2001:470:482f::5)
//	POLL_INTERVAL          default 5m
//	ITEM_RATE              item lookups and recipe crawl requests per second, default 3
//	LISTEN                 /healthz and /metrics, default [::]:8080
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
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
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"homelab/wow-ah/internal/blob"
	"homelab/wow-ah/internal/bnet"
	"homelab/wow-ah/internal/collector"
	"homelab/wow-ah/internal/ratelimit"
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

	interval, err := time.ParseDuration(env("POLL_INTERVAL", "5m"))
	if err != nil {
		return fmt.Errorf("POLL_INTERVAL: %w", err)
	}
	itemRate, err := strconv.ParseFloat(env("ITEM_RATE", "3"), 64)
	if err != nil || itemRate <= 0 {
		return fmt.Errorf("ITEM_RATE: must be a positive number")
	}

	store, err := blobStore(ctx)
	if err != nil {
		return err
	}

	addrs := env("VALKEY_ADDRS", "")
	if addrs == "" {
		return errors.New("VALKEY_ADDRS is required: every Battle.net request must count against the shared budget")
	}
	pw, err := os.ReadFile(env("VALKEY_PASSWORD_FILE", "/run/secrets/valkey/password"))
	if err != nil {
		return fmt.Errorf("valkey password: %w", err)
	}
	vcfg := ratelimit.ValkeyConfig{Addrs: strings.Split(addrs, ","), Username: env("VALKEY_USERNAME", "wow-ah"),
		Password: strings.TrimSpace(string(pw))}
	if ip := env("VALKEY_SOURCE_IP", ""); ip != "" {
		if vcfg.SourceIP = net.ParseIP(ip); vcfg.SourceIP == nil {
			return fmt.Errorf("VALKEY_SOURCE_IP: not an address: %q", ip)
		}
	}
	vs, err := ratelimit.NewValkeyStore(vcfg)
	if err != nil {
		return err
	}
	defer vs.Close()
	lim := ratelimit.New(vs, log)

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	metrics := collector.NewMetrics(reg)
	usage := prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "wowah_bnet_requests_last_hour",
		Help: "Battle.net requests counted in the shared budget over the last hour, by every caller."},
		func() float64 {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			n, err := lim.Usage(ctx)
			if err != nil {
				return -1
			}
			return float64(n)
		})
	reg.MustRegister(usage)

	secrets := env("BNET_SECRETS_DIR", "/run/secrets/battlenet")
	api := &bnet.Client{
		HTTP:             &http.Client{Timeout: 2 * time.Minute},
		Limiter:          lim,
		Region:           env("BNET_REGION", "us"),
		ClientIDFile:     env("BNET_CLIENT_ID_FILE", secrets+"/CLIENT_ID"),
		ClientSecretFile: env("BNET_CLIENT_SECRET_FILE", secrets+"/CLIENT_SECRET"),
		OnResponse: func(endpoint string, status int) {
			metrics.Requests.WithLabelValues(endpoint, strconv.Itoa(status)).Inc()
		},
	}
	c := &collector.Collector{API: api, Blob: store, Log: log, Usage: lim.Usage, ItemRate: itemRate, Metrics: metrics}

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

	log.Info("collecting", "interval", interval, "item_rate", itemRate, "region", api.Region)
	c.Run(ctx, interval)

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
	return &blob.S3{Client: client, Bucket: env("BUCKET", "wow-ah")}, nil
}
