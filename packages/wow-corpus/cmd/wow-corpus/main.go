// wow-corpus builds the WoW Forever knowledge corpus in the RGW bucket
// wow-corpus (ait epic nix-vuUmz): client tables per build, the entity index
// comparing Forever with Classic Era and with its previous build, forum and
// Warcraft Tavern text, the changes Blizzard's posts announce, and the claims
// labelled from them.
//
//	wow-corpus worker [flags]           the Temporal worker (k8s/manifests/wow-corpus)
//	wow-corpus run [flags] [stage ...]  run stages here, in order (all by default):
//	                                    detect snapshot index forums tavern hotfix tag search
//
// Storage: BLOB_DIR (a local directory) or BUCKET (default wow-corpus) on
// RGW, with AWS_ROLE_ARN and AWS_WEB_IDENTITY_TOKEN_FILE in the cluster, or
// an AWS_PROFILE on talos.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/uber-go/tally/v4"
	tallyprom "github.com/uber-go/tally/v4/prometheus"
	sdktally "go.temporal.io/sdk/contrib/tally"
	"go.temporal.io/sdk/worker"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/hotfix"
	"homelab/wow-corpus/internal/search"
	"homelab/wow-corpus/internal/temporalconn"
	wk "homelab/wow-corpus/internal/worker"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: wow-corpus worker|run [flags] [stage ...]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "worker":
		err = runWorker(os.Args[2:])
	case "run":
		err = runStages(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		slog.Error("wow-corpus", "error", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func store(ctx context.Context) (blob.Store, error) {
	if dir := os.Getenv("BLOB_DIR"); dir != "" {
		return blob.Dir(dir), nil
	}
	opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion("default")}
	if arn := os.Getenv("AWS_ROLE_ARN"); arn != "" {
		opts = append(opts, awsconfig.WithWebIdentityRoleCredentialOptions(func(o *stscreds.WebIdentityRoleOptions) {
			o.RoleARN = arn
		}))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("AWS config: %w", err)
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.UsePathStyle = true
		if o.BaseEndpoint == nil {
			o.BaseEndpoint = aws.String("https://rgw.home.garvey.sh")
		}
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return &blob.S3{Client: client, Bucket: env("BUCKET", "wow-corpus")}, nil
}

// searchConfig reads the search stage's settings from the environment:
// CORPUS_PG_DSN (a libpq connection string for corpus-pg), EMBED_URL (an
// OpenAI-compatible base URL), EMBED_MODEL and EMBED_KEY_FILE. Without
// CORPUS_PG_DSN the stage does nothing.
func searchConfig() (search.Config, error) {
	c := search.DefaultConfig
	c.DSN = os.Getenv("CORPUS_PG_DSN")
	c.EmbedURL = os.Getenv("EMBED_URL")
	c.EmbedModel = env("EMBED_MODEL", c.EmbedModel)
	if f := os.Getenv("EMBED_KEY_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return c, err
		}
		c.EmbedKey = strings.TrimSpace(string(b))
	}
	return c, nil
}

// hotfixConfig reads the hotfix stage's model: the same litellm as the
// embedder (EMBED_URL, EMBED_KEY_FILE), and HOTFIX_MODEL. Without EMBED_URL the
// stage does nothing.
func hotfixConfig(sc search.Config) hotfix.Config {
	c := hotfix.DefaultConfig
	c.URL, c.Key = sc.EmbedURL, sc.EmbedKey
	c.Model = env("HOTFIX_MODEL", c.Model)
	return c
}

func runStages(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	lim := wk.DefaultLimits
	fs.IntVar(&lim.WagoMax, "wago-max", lim.WagoMax, "wago.tools requests per stage")
	fs.IntVar(&lim.ForumsMax, "forums-max", lim.ForumsMax, "forum requests")
	fs.IntVar(&lim.TavernMax, "tavern-max", lim.TavernMax, "Warcraft Tavern requests")
	fs.DurationVar(&lim.ForumsInterval, "forums-interval", lim.ForumsInterval, "least time between forum requests")
	sc, err := searchConfig()
	if err != nil {
		return err
	}
	fs.IntVar(&sc.EmbedMax, "embed-max", sc.EmbedMax, "most chunks the search stage embeds")
	fs.DurationVar(&sc.EmbedTime, "embed-time", sc.EmbedTime, "most time the search stage spends embedding")
	hc := hotfixConfig(sc)
	fs.IntVar(&hc.Max, "hotfix-max", hc.Max, "most posts the hotfix stage reads")
	fs.Parse(args)
	stages := fs.Args()
	if len(stages) == 0 {
		stages = wk.Stages
	}
	for _, s := range stages {
		if !slices.Contains(wk.Stages, s) {
			return fmt.Errorf("unknown stage %q (stages: %v)", s, wk.Stages)
		}
	}
	ctx := context.Background()
	st, err := store(ctx)
	if err != nil {
		return err
	}
	status := wk.NewStatus(nil)
	if err := status.Load(ctx, st); err != nil {
		return err
	}
	a := &wk.Activities{Store: st, Limits: lim, Status: status, SearchConfig: sc, HotfixConfig: hc}
	var run wk.Result
	run.Results, run.Errors = map[string]json.RawMessage{}, map[string]string{}
	defer func() {
		if err := status.Record(ctx, st, run, time.Now()); err != nil {
			slog.Error("status", "error", err)
		}
	}()
	fns := map[string]func(context.Context) (any, error){
		"detect":   func(c context.Context) (any, error) { return a.Detect(c) },
		"snapshot": func(c context.Context) (any, error) { return a.Snapshot(c) },
		"index":    func(c context.Context) (any, error) { return a.Index(c) },
		"forums":   func(c context.Context) (any, error) { return a.Forums(c) },
		"tavern":   func(c context.Context) (any, error) { return a.Tavern(c) },
		"hotfix":   func(c context.Context) (any, error) { return a.Hotfix(c) },
		"tag":      func(c context.Context) (any, error) { return a.Tag(c) },
		"search":   func(c context.Context) (any, error) { return a.Search(c) },
	}
	for _, s := range wk.Stages {
		if !slices.Contains(stages, s) {
			continue
		}
		start := time.Now()
		res, err := fns[s](ctx)
		b, _ := json.Marshal(res)
		slog.Info("stage", "stage", s, "took", time.Since(start).Round(time.Second), "result", string(b))
		if err != nil {
			run.Errors[s] = err.Error()
			return fmt.Errorf("%s: %w", s, err)
		}
		run.Results[s] = b
	}
	return nil
}

func runWorker(args []string) error {
	fs := flag.NewFlagSet("worker", flag.ExitOnError)
	var tc temporalconn.Config
	tc.Flags(fs)
	metricsAddr := fs.String("metrics-listen", ":9090", "Address of the Prometheus /metrics endpoint")
	fs.Parse(args)
	ctx := context.Background()
	st, err := store(ctx)
	if err != nil {
		return err
	}

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	scope, closer := tally.NewRootScope(tally.ScopeOptions{
		CachedReporter: tallyprom.NewReporter(tallyprom.Options{
			Registerer:      reg,
			OnRegisterError: func(err error) { slog.Error("temporal metric", "error", err) },
		}),
		Separator:       tallyprom.DefaultSeparator,
		SanitizeOptions: &sdktally.PrometheusSanitizeOptions,
	}, time.Second)
	defer closer.Close()
	tc.MetricsHandler = sdktally.NewMetricsHandler(sdktally.NewPrometheusNamingScope(scope))

	status := wk.NewStatus(reg)
	if err := status.Load(ctx, st); err != nil {
		slog.Warn("status", "error", err)
	}
	go func() {
		mux := http.NewServeMux()
		mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
		err := http.ListenAndServe(*metricsAddr, mux)
		slog.Error("metrics endpoint", "error", err)
		os.Exit(1)
	}()

	c, err := tc.Dial()
	if err != nil {
		return fmt.Errorf("temporal: %w", err)
	}
	defer c.Close()
	if err := wk.EnsureSchedule(ctx, c.ScheduleClient()); err != nil {
		return fmt.Errorf("schedule %s: %w", wk.ScheduleID, err)
	}
	w := worker.New(c, wk.TaskQueue, worker.Options{
		Identity: "wow-corpus@" + os.Getenv("HOSTNAME"),
		// One stage at a time: the stages share the bucket's state files.
		MaxConcurrentActivityExecutionSize: 1,
	})
	w.RegisterWorkflow(wk.WowCorpusUpdate)
	sc, err := searchConfig()
	if err != nil {
		return err
	}
	w.RegisterActivity(&wk.Activities{Store: st, Limits: wk.DefaultLimits, Status: status, SearchConfig: sc, HotfixConfig: hotfixConfig(sc)})
	return w.Run(worker.InterruptCh())
}
