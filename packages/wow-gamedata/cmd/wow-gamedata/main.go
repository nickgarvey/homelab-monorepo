// wow-gamedata keeps forever-db's WoW Forever game database
// (github.com/foreverfraddons/forever-db, release "latest") in the RGW bucket
// wow-gamedata (or a local directory, for dev): every release as published,
// and each one decoded into Parquet tables once it passes the sanity gate.
// See internal/syncer for the bucket layout.
//
// The same process serves the current version as a read-only JSON API,
// joined with the crafting recipes the wow-ah collector keeps in the bucket
// wow-ah; see internal/api for the endpoints.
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
//	RECIPES_BUCKET  the bucket holding recipes/ (default wow-ah)
//	RECIPES_ROLE_ARN the role to read RECIPES_BUCKET with (a role reaches one
//	                bucket), using the same web identity token; unset: the
//	                default credentials
//	RECIPES_BLOB_DIR a local directory instead of RECIPES_BUCKET (dev runs)
//	RELOAD_INTERVAL how often the API looks for a new current.json or recipe
//	                file (default 1m)
//	LISTEN          the API, /healthz and /metrics, default [::]:8080
//	ADMIN_LISTEN    the approval endpoints, default 127.0.0.1:8082 (8081 is the
//	                spiffe-helper sidecar's health port): loopback, so
//	                only a process in the pod reaches them (kubectl exec)
//
// Flags:
//
//	-once           run one check, print status.json's state, and exit (non-zero on error)
//	-rejected       print the version the gate refuses, with every table whose
//	                count changed, from the running service (ADMIN_LISTEN)
//	-approve V      have the running service take the refused version V without
//	                the gate
//
// The admin endpoints the last two call:
//
//	GET  /rejected            the refusal as JSON; 404 when none
//	POST /approve?version=V   take V; 409 when V is not the refused version
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"homelab/wow-gamedata/internal/api"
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
	rejected := flag.Bool("rejected", false, "print the refused version from the running service")
	approve := flag.String("approve", "", "have the running service take this refused version")
	flag.Parse()
	if *rejected || *approve != "" {
		if err := admin(env("ADMIN_LISTEN", "127.0.0.1:8082"), *approve); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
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
	reload, err := time.ParseDuration(env("RELOAD_INTERVAL", "1m"))
	if err != nil || reload <= 0 {
		return fmt.Errorf("RELOAD_INTERVAL: must be a positive duration")
	}
	store, err := blobStore(ctx, env("BLOB_DIR", ""), env("BUCKET", "wow-gamedata"), "")
	if err != nil {
		return err
	}
	recipeStore, err := blobStore(ctx, env("RECIPES_BLOB_DIR", ""), env("RECIPES_BUCKET", "wow-ah"), env("RECIPES_ROLE_ARN", ""))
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

	loader := &api.Loader{Game: store, Recipes: recipeStore, Log: log, Metrics: api.NewMetrics(reg)}
	mux := http.NewServeMux()
	loader.Register(mux)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	srv := &http.Server{Addr: env("LISTEN", "[::]:8080"), Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http", "error", err)
			stop()
		}
	}()

	adm := &http.Server{Addr: env("ADMIN_LISTEN", "127.0.0.1:8082"), Handler: adminMux(s), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := adm.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("admin http", "error", err)
			stop()
		}
	}()

	go loader.Run(ctx, reload)
	log.Info("syncing", "repo", gh.Repo, "interval", interval, "api_interval", apiInterval, "reload_interval", reload)
	s.Run(ctx, interval)

	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return errors.Join(srv.Shutdown(shut), adm.Shutdown(shut))
}

func adminMux(s *syncer.Syncer) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rejected", func(w http.ResponseWriter, _ *http.Request) {
		r := s.Rejected()
		if r == nil {
			http.Error(w, "no version is refused", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		b, _ := json.MarshalIndent(r, "", "  ")
		_, _ = w.Write(append(b, '\n'))
	})
	mux.HandleFunc("POST /approve", func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query().Get("version")
		switch err := s.Approve(r.Context(), v); {
		case errors.Is(err, syncer.ErrNotRejected):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			_, _ = fmt.Fprintf(w, "approved %s: now current\n", v)
		}
	})
	return mux
}

// admin calls the running service's admin endpoints: GET /rejected, or
// POST /approve when version is set.
func admin(addr, version string) error {
	c := &http.Client{Timeout: 5 * time.Minute} // an approval decodes and writes every table
	var resp *http.Response
	var err error
	if version == "" {
		resp, err = c.Get("http://" + addr + "/rejected")
	} else {
		resp, err = c.Post("http://"+addr+"/approve?version="+url.QueryEscape(version), "", nil)
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	_, err = os.Stdout.Write(body)
	return err
}

// blobStore is dir when set, else bucket, with roleARN in place of
// AWS_ROLE_ARN when set.
func blobStore(ctx context.Context, dir, bucket, roleARN string) (blob.Store, error) {
	if dir != "" {
		return blob.Dir(dir), nil
	}
	opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion("default")}
	if roleARN != "" {
		opts = append(opts, awsconfig.WithWebIdentityRoleCredentialOptions(func(o *stscreds.WebIdentityRoleOptions) {
			o.RoleARN = roleARN
		}))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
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
	return &blob.S3{Client: client, Bucket: bucket}, nil
}
