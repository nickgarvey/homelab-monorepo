package collector

import (
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	"homelab/wow-ah/internal/snapshot"
)

// Metrics are the collector's Prometheus metrics, all prefixed wowah_.
type Metrics struct {
	Requests                *prometheus.CounterVec // by endpoint and HTTP status; set from bnet.Client.OnResponse
	snapshots               *prometheus.CounterVec
	pollErrors              *prometheus.CounterVec
	itemsChangedSameVersion prometheus.Counter
	cycles                  *prometheus.CounterVec
	lastModified            *prometheus.GaugeVec
	stale                   prometheus.Gauge
	itemsKnown, itemsPend   prometheus.Gauge
	lastSuccess             prometheus.Gauge
	bucketBytes             prometheus.Gauge
	recipesFetched          prometheus.Counter
	recipeTasksDropped      prometheus.Counter
	recipesPending          prometheus.Gauge
	recipeCrawlRunning      prometheus.Gauge
	recipes                 prometheus.Gauge
	recipeLastCrawl         prometheus.Gauge
	staticBuild             prometheus.Gauge
}

// NewMetrics registers on reg (nil: a private registry, for tests).
func NewMetrics(reg prometheus.Registerer) *Metrics {
	if reg == nil {
		reg = prometheus.NewRegistry()
	}
	m := &Metrics{
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowah_bnet_requests_total",
			Help: "Battle.net API responses by API call (token, index, auctions, commodities, item, profession, recipe) and HTTP status. Not \"endpoint\": the PodMonitor sets that label."}, []string{"api", "code"}),
		snapshots: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowah_snapshots_total",
			Help: "Snapshots stored."}, []string{"house", "kind"}),
		pollErrors: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowah_poll_errors_total",
			Help: "Failed polls of one house and kind."}, []string{"house", "kind"}),
		itemsChangedSameVersion: prometheus.NewCounter(prometheus.CounterOpts{Name: "wowah_items_changed_same_version_total",
			Help: "Items whose details changed without a static data version change."}),
		cycles: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowah_cycles_total",
			Help: "Collector cycles by result."}, []string{"result"}),
		lastModified: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "wowah_snapshot_last_modified_seconds",
			Help: "Last-Modified of the newest stored snapshot, Unix seconds."}, []string{"house", "kind"}),
		stale: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_stale_snapshots",
			Help: "House/kind pairs not updated within the stale threshold."}),
		itemsKnown: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_items_known",
			Help: "Distinct items seen in any snapshot."}),
		itemsPend: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_items_pending",
			Help: "Items waiting for a lookup or recheck."}),
		lastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_last_success_seconds",
			Help: "When a cycle last finished without error, Unix seconds."}),
		bucketBytes: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_bucket_bytes",
			Help: "Total size of the bucket, measured once a day."}),
		recipesFetched: prometheus.NewCounter(prometheus.CounterOpts{Name: "wowah_recipes_fetched_total",
			Help: "Recipes fetched and stored by the recipe crawl."}),
		recipeTasksDropped: prometheus.NewCounter(prometheus.CounterOpts{Name: "wowah_recipe_crawl_dropped_total",
			Help: "Recipe crawl requests given up on after repeated failures."}),
		recipesPending: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_recipes_pending",
			Help: "Requests left in the running recipe crawl."}),
		recipeCrawlRunning: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_recipe_crawl_running",
			Help: "1 while a recipe crawl runs."}),
		recipes: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_recipes",
			Help: "Recipes stored by the last complete crawl."}),
		recipeLastCrawl: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_recipe_crawl_last_complete_seconds",
			Help: "When the last recipe crawl finished, Unix seconds."}),
		staticBuild: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowah_static_namespace_build",
			Help: "The client build number in the Battle.net static namespace the item probe last saw (static-1.60.1_70399-forever-us: 70399)."}),
	}
	reg.MustRegister(m.Requests, m.snapshots, m.pollErrors, m.itemsChangedSameVersion, m.cycles,
		m.lastModified, m.stale, m.itemsKnown, m.itemsPend, m.lastSuccess, m.bucketBytes,
		m.recipesFetched, m.recipeTasksDropped, m.recipesPending, m.recipeCrawlRunning, m.recipes, m.recipeLastCrawl, m.staticBuild)
	return m
}

func (m *Metrics) observe(c *Collector, err error) {
	if err != nil {
		m.cycles.WithLabelValues("error").Inc()
	} else {
		m.cycles.WithLabelValues("ok").Inc()
		m.lastSuccess.Set(float64(c.now().Unix()))
	}
	for _, h := range c.st.Houses {
		for _, kind := range snapshot.Kinds {
			if t, ok := c.st.Snapshots[snapKey(h.ID, kind)]; ok {
				m.lastModified.WithLabelValues(strconv.Itoa(h.ID), kind).Set(float64(t.Unix()))
			}
		}
	}
	m.stale.Set(float64(len(c.stale())))
	m.itemsKnown.Set(float64(len(c.st.Items)))
	m.itemsPend.Set(float64(len(c.pending())))
	if n, ok := namespaceBuild(c.st.StaticNamespace); ok {
		m.staticBuild.Set(float64(n))
	}
	if !c.st.BucketMeasuredAt.IsZero() {
		m.bucketBytes.Set(float64(c.st.BucketBytes))
	}
	r := c.st.Recipes
	m.recipesPending.Set(float64(len(r.Queue)))
	m.recipeCrawlRunning.Set(0)
	if r.CrawlVersion != "" {
		m.recipeCrawlRunning.Set(1)
	}
	if !r.LastCrawl.IsZero() {
		m.recipes.Set(float64(r.Count))
		m.recipeLastCrawl.Set(float64(r.LastCrawl.Unix()))
	}
}

// namespaceBuild is the build number in a static namespace such as
// static-1.60.1_70399-forever-us.
func namespaceBuild(ns string) (int, bool) {
	_, rest, ok := strings.Cut(ns, "_")
	if !ok {
		return 0, false
	}
	num, _, _ := strings.Cut(rest, "-")
	n, err := strconv.Atoi(num)
	return n, err == nil
}
