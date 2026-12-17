// Package worker runs the stages as the Temporal workflow
// WowCorpusUpdate, one activity per stage, from the Schedule
// wow-corpus-update (every six hours). Every stage is idempotent: it skips
// what the bucket already has, so a retry or an extra run adds nothing. A
// failed stage does not stop the later ones (each copes with the earlier
// ones having nothing new); the run fails at the end if any stage failed.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"homelab/wow-corpus/internal/blob"
	"homelab/wow-corpus/internal/builds"
	"homelab/wow-corpus/internal/fetch"
	"homelab/wow-corpus/internal/forums"
	"homelab/wow-corpus/internal/hotfix"
	"homelab/wow-corpus/internal/index"
	"homelab/wow-corpus/internal/search"
	"homelab/wow-corpus/internal/snapshot"
	"homelab/wow-corpus/internal/tag"
	"homelab/wow-corpus/internal/tavern"
)

// TaskQueue is the worker's task queue, in Temporal namespace wow-corpus.
const TaskQueue = "wow-corpus"

// ScheduleID is the Schedule that starts WowCorpusUpdate.
const ScheduleID = "wow-corpus-update"

// WorkflowType is the workflow's type name.
const WorkflowType = "WowCorpusUpdate"

// Stages, in order.
var Stages = []string{"detect", "snapshot", "index", "forums", "tavern", "hotfix", "tag", "search"}

// Limits is how politely each site is fetched: the least time between
// requests and the most requests per run.
type Limits struct {
	WagoInterval, ForumsInterval, TavernInterval time.Duration
	WagoMax, ForumsMax, TavernMax                int
}

// DefaultLimits: a first run's snapshots (about 20 builds of 16 tables) fit in
// the wago cap; the forum, at about three requests a second, is the fastest.
var DefaultLimits = Limits{
	WagoInterval: 2 * time.Second, ForumsInterval: 300 * time.Millisecond, TavernInterval: 3 * time.Second,
	WagoMax: 1500, ForumsMax: 3000, TavernMax: 400,
}

// Activities are the stages. Each makes its own fetch clients, so the caps
// are per run.
type Activities struct {
	Store  blob.Store
	Limits Limits
	Now    func() time.Time
	Status *Status
	// Search is where the search stage keeps the index (internal/search).
	SearchConfig search.Config
	// HotfixConfig is the model the hotfix stage reads Blizzard's posts with.
	HotfixConfig hotfix.Config
	// Transport, if set, carries every request (tests).
	Transport http.RoundTripper
}

func (a *Activities) client(interval time.Duration, max int) *fetch.Client {
	c := fetch.New(interval, max)
	if a.Transport != nil {
		c.HTTP.Transport = a.Transport
	}
	return c
}

func (a *Activities) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// SnapshotResult is what the snapshot stage did.
type SnapshotResult struct {
	Taken    []string `json:"taken"`
	Rejected []string `json:"rejected,omitempty"`
	Stopped  string   `json:"stopped,omitempty"`
}

// IndexResult is what the index stage did.
type IndexResult struct {
	Built []string `json:"built"`
}

// ErrTypeRejected is the error type of a snapshot the gate refused.
const ErrTypeRejected = "SnapshotRejected"

// Detect is stage 1.
func (a *Activities) Detect(ctx context.Context) (builds.Result, error) {
	c := a.client(a.Limits.WagoInterval, a.Limits.WagoMax)
	return builds.Detect(ctx, a.Store, c, a.now())
}

// Snapshot is stage 2: every Forever build and the newest Classic Era build
// not yet taken, oldest first.
func (a *Activities) Snapshot(ctx context.Context) (SnapshotResult, error) {
	var res SnapshotResult
	s, err := builds.Load(ctx, a.Store)
	if err != nil {
		return res, err
	}
	jobs, err := snapshot.Pending(ctx, a.Store, s)
	if err != nil {
		return res, err
	}
	c := a.client(a.Limits.WagoInterval, a.Limits.WagoMax)
	for _, j := range jobs {
		prev, err := snapshot.Previous(ctx, a.Store, s, j.Product, j.Version)
		if err != nil {
			return res, err
		}
		m, err := snapshot.Take(ctx, a.Store, c, j.Product, j.Version, prev, a.now())
		switch {
		case errors.Is(err, snapshot.ErrRejected):
			res.Rejected = append(res.Rejected, err.Error())
			continue
		case errors.Is(err, fetch.ErrStop):
			res.Stopped = err.Error()
			return res, nil // the next run goes on
		case err != nil:
			return res, err
		}
		if m != nil {
			res.Taken = append(res.Taken, j.Product+" "+j.Version)
		}
	}
	if len(res.Rejected) > 0 {
		return res, temporal.NewNonRetryableApplicationError(strings.Join(res.Rejected, "; "), ErrTypeRejected, nil, res)
	}
	return res, nil
}

// Index is stage 3.
func (a *Activities) Index(ctx context.Context) (IndexResult, error) {
	var res IndexResult
	s, err := builds.Load(ctx, a.Store)
	if err != nil {
		return res, err
	}
	jobs, err := index.Pending(ctx, a.Store, s)
	if err != nil {
		return res, err
	}
	for _, j := range jobs {
		d, err := index.Build(ctx, a.Store, j.Forever, j.Era, j.Prev, a.now())
		if err != nil {
			return res, fmt.Errorf("index %s/%s: %w", j.Forever, j.Era, err)
		}
		if d != nil {
			res.Built = append(res.Built, j.Forever+"/"+j.Era)
		}
	}
	return res, nil
}

// Forums is stage 4 for the forum: every category in forums.Sources.
func (a *Activities) Forums(ctx context.Context) (forums.Result, error) {
	c := a.client(a.Limits.ForumsInterval, a.Limits.ForumsMax)
	return forums.FetchAll(ctx, forums.Sources, a.Store, c, a.now)
}

// Tavern is stage 4 for Warcraft Tavern.
func (a *Activities) Tavern(ctx context.Context) (tavern.Result, error) {
	c := a.client(a.Limits.TavernInterval, a.Limits.TavernMax)
	return tavern.Fetch(ctx, a.Store, c, a.now)
}

// Hotfix lists the changes Blizzard's own posts announce (internal/hotfix).
func (a *Activities) Hotfix(ctx context.Context) (hotfix.Result, error) {
	return hotfix.Run(ctx, a.Store, a.HotfixConfig, a.now())
}

// Tag is stage 5.
func (a *Activities) Tag(ctx context.Context) (tag.Result, error) {
	return tag.Run(ctx, a.Store, a.now())
}

// Search is stage 6: the search index in corpus-pg.
func (a *Activities) Search(ctx context.Context) (search.Result, error) {
	return search.Run(ctx, a.Store, a.SearchConfig)
}

// Record saves the run's outcome (state/status.json) and sets the metrics.
func (a *Activities) Record(ctx context.Context, r Result) error {
	return a.Status.Record(ctx, a.Store, r, a.now())
}

// Result is the workflow's result: each stage's result as JSON, and its
// error if it failed.
type Result struct {
	Results map[string]json.RawMessage `json:"results"`
	Errors  map[string]string          `json:"errors,omitempty"`
}

// ErrTypeFailed is the error type of a run in which a stage failed.
const ErrTypeFailed = "StageFailed"

func options(d time.Duration) workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: d,
		RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Minute, BackoffCoefficient: 2,
			MaximumInterval: 15 * time.Minute, MaximumAttempts: 3},
	}
}

// Timeouts per stage: the fetch caps bound the slow ones (3000 requests at
// 0.3 s is 15 minutes).
var timeouts = map[string]time.Duration{
	"detect": 5 * time.Minute, "snapshot": 2 * time.Hour, "index": time.Hour,
	"forums": 3 * time.Hour, "tavern": time.Hour, "hotfix": time.Hour, "tag": time.Hour, "search": 2 * time.Hour, "record": time.Minute,
}

// WowCorpusUpdate runs every stage in order.
func WowCorpusUpdate(ctx workflow.Context) (Result, error) {
	var a *Activities
	res := Result{Results: map[string]json.RawMessage{}, Errors: map[string]string{}}
	run := func(stage string, fn any) {
		actx := workflow.WithActivityOptions(ctx, options(timeouts[stage]))
		var out json.RawMessage
		if err := workflow.ExecuteActivity(actx, fn).Get(ctx, &out); err != nil {
			workflow.GetLogger(ctx).Error("stage failed", "stage", stage, "error", err)
			res.Errors[stage] = err.Error()
			return
		}
		res.Results[stage] = out
	}
	run("detect", a.Detect)
	run("snapshot", a.Snapshot)
	run("index", a.Index)
	run("forums", a.Forums)
	run("tavern", a.Tavern)
	run("hotfix", a.Hotfix)
	run("tag", a.Tag)
	run("search", a.Search)
	rctx := workflow.WithActivityOptions(ctx, options(timeouts["record"]))
	if err := workflow.ExecuteActivity(rctx, a.Record, res).Get(ctx, nil); err != nil {
		res.Errors["record"] = err.Error()
	}
	if len(res.Errors) > 0 {
		var msgs []string
		for _, s := range append(append([]string{}, Stages...), "record") {
			if e, ok := res.Errors[s]; ok {
				msgs = append(msgs, s+": "+e)
			}
		}
		return res, temporal.NewNonRetryableApplicationError(strings.Join(msgs, "; "), ErrTypeFailed, nil, res)
	}
	return res, nil
}

// EnsureSchedule creates the Schedule, every six hours at :17 UTC, with a
// first run now, if it does not exist. An existing Schedule is left as it
// is.
func EnsureSchedule(ctx context.Context, c client.ScheduleClient) error {
	_, err := c.Create(ctx, client.ScheduleOptions{
		ID: ScheduleID,
		Spec: client.ScheduleSpec{
			Calendars: []client.ScheduleCalendarSpec{{
				Hour:   []client.ScheduleRange{{Start: 0, End: 23, Step: 6}},
				Minute: []client.ScheduleRange{{Start: 17}},
			}},
			TimeZoneName: "UTC",
		},
		Action: &client.ScheduleWorkflowAction{
			ID:                       ScheduleID,
			Workflow:                 WorkflowType,
			TaskQueue:                TaskQueue,
			WorkflowExecutionTimeout: 12 * time.Hour,
		},
		Overlap:            enumspb.SCHEDULE_OVERLAP_POLICY_SKIP,
		TriggerImmediately: true,
		Note:               "created by wow-corpus",
	})
	if errors.Is(err, temporal.ErrScheduleAlreadyRunning) {
		return nil
	}
	return err
}

// Status is the newest outcome of each stage, kept in state/status.json so
// a restarted worker exports it again, and as metrics.
type Status struct {
	mu          sync.Mutex
	Stages      map[string]StageStatus `json:"stages"`
	lastSuccess *prometheus.GaugeVec
	failed      *prometheus.GaugeVec
	stopped     *prometheus.GaugeVec
	build       *prometheus.GaugeVec
	buildNumber *prometheus.GaugeVec
}

// StageStatus is a stage's newest outcome.
type StageStatus struct {
	LastRun     time.Time `json:"last_run"`
	LastSuccess time.Time `json:"last_success,omitempty"`
	Error       string    `json:"error,omitempty"`
	Stopped     string    `json:"stopped,omitempty"` // a fetch that ended early
}

const statusKey = "state/status.json"

// NewStatus registers the metrics with reg.
func NewStatus(reg prometheus.Registerer) *Status {
	s := &Status{
		Stages: map[string]StageStatus{},
		lastSuccess: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "wow_corpus_stage_last_success_timestamp_seconds",
			Help: "When the stage last succeeded.",
		}, []string{"stage"}),
		failed: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "wow_corpus_stage_failed",
			Help: "1 if the stage failed in the newest run.",
		}, []string{"stage"}),
		stopped: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "wow_corpus_fetch_stopped",
			Help: "1 if the stage's fetching ended early in the newest run (the site refused, failed, or the run's cap was reached).",
		}, []string{"stage"}),
		build: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "wow_corpus_latest_build_info",
			Help: "1, labelled with the newest build of each product in state/builds.json.",
		}, []string{"product", "version"}),
		buildNumber: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "wow_corpus_latest_build_number",
			Help: "The newest build number of each product in state/builds.json (1.60.1.71309: 71309).",
		}, []string{"product"}),
	}
	if reg != nil {
		reg.MustRegister(s.lastSuccess, s.failed, s.stopped, s.build, s.buildNumber)
	}
	return s
}

// Load reads state/status.json (at start) and sets the metrics from it.
func (s *Status) Load(ctx context.Context, st blob.Store) error {
	b, err := st.Get(ctx, statusKey)
	if errors.Is(err, blob.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := json.Unmarshal(b, s); err != nil {
		return err
	}
	s.export()
	return s.exportBuilds(ctx, st)
}

func (s *Status) export() {
	for stage, x := range s.Stages {
		if !x.LastSuccess.IsZero() {
			s.lastSuccess.WithLabelValues(stage).Set(float64(x.LastSuccess.Unix()))
		}
		s.failed.WithLabelValues(stage).Set(b2f(x.Error != ""))
		s.stopped.WithLabelValues(stage).Set(b2f(x.Stopped != ""))
	}
}

func (s *Status) exportBuilds(ctx context.Context, st blob.Store) error {
	bs, err := builds.Load(ctx, st)
	if err != nil {
		return err
	}
	s.build.Reset()
	for _, p := range []string{builds.Forever, builds.ClassicEra} {
		if b, ok := bs.Latest(p); ok {
			s.build.WithLabelValues(p, b.Version).Set(1)
			s.buildNumber.WithLabelValues(p).Set(float64(b.Number()))
		}
	}
	return nil
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// Record merges a run's result: the stages it ran.
func (s *Status) Record(ctx context.Context, st blob.Store, r Result, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, stage := range Stages {
		_, ran := r.Results[stage]
		if _, failed := r.Errors[stage]; !ran && !failed {
			continue // not run (a partial run of the CLI)
		}
		x := s.Stages[stage]
		x.LastRun = now.UTC()
		x.Error, x.Stopped = r.Errors[stage], ""
		if raw, ok := r.Results[stage]; ok {
			x.LastSuccess = now.UTC()
			var st struct {
				Stopped string `json:"stopped"`
			}
			if json.Unmarshal(raw, &st) == nil {
				x.Stopped = st.Stopped
			}
		}
		s.Stages[stage] = x
	}
	s.export()
	if err := s.exportBuilds(ctx, st); err != nil {
		slog.Warn("builds metric", "error", err)
	}
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	return st.Put(ctx, statusKey, b, "application/json")
}
