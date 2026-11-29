package collector

import (
	"strconv"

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
}

// NewMetrics registers on reg (nil: a private registry, for tests).
func NewMetrics(reg prometheus.Registerer) *Metrics {
	if reg == nil {
		reg = prometheus.NewRegistry()
	}
	m := &Metrics{
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowah_bnet_requests_total",
			Help: "Battle.net API responses by API call (token, index, auctions, commodities, item) and HTTP status. Not \"endpoint\": the PodMonitor sets that label."}, []string{"api", "code"}),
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
	}
	reg.MustRegister(m.Requests, m.snapshots, m.pollErrors, m.itemsChangedSameVersion, m.cycles,
		m.lastModified, m.stale, m.itemsKnown, m.itemsPend, m.lastSuccess, m.bucketBytes)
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
	if !c.st.BucketMeasuredAt.IsZero() {
		m.bucketBytes.Set(float64(c.st.BucketBytes))
	}
}
