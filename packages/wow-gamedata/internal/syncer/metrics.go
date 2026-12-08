package syncer

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Metrics are the syncer's Prometheus metrics, all prefixed wowgd_.
type Metrics struct {
	Requests     *prometheus.CounterVec // GitHub responses; set from github.Client.OnResponse
	RateLimit    prometheus.Gauge       // set from github.Client.OnRateLimit
	checks       *prometheus.CounterVec
	lastCheckOK  prometheus.Gauge
	published    prometheus.Gauge
	gateFailures prometheus.Counter
	rejected     prometheus.Gauge
	entries      *prometheus.GaugeVec
}

// NewMetrics registers on reg (nil: a private registry, for tests).
func NewMetrics(reg prometheus.Registerer) *Metrics {
	if reg == nil {
		reg = prometheus.NewRegistry()
	}
	m := &Metrics{
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowgd_github_requests_total",
			Help: "GitHub responses by call (head, release, download) and HTTP status (0: no response)."}, []string{"call", "code"}),
		RateLimit: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowgd_github_ratelimit_remaining",
			Help: "X-RateLimit-Remaining of the last GitHub API answer (60 an hour per IP, unauthenticated)."}),
		checks: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "wowgd_checks_total",
			Help: "Release checks by result (ok, error). A gate rejection is an ok check."}, []string{"result"}),
		lastCheckOK: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowgd_last_check_success_seconds",
			Help: "When a check last finished without error, Unix seconds."}),
		published: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowgd_current_version_published_seconds",
			Help: "published_at of the version being served, Unix seconds."}),
		gateFailures: prometheus.NewCounter(prometheus.CounterOpts{Name: "wowgd_gate_failures_total",
			Help: "Releases the sanity gate refused (or that did not decode)."}),
		rejected: prometheus.NewGauge(prometheus.GaugeOpts{Name: "wowgd_gate_rejected",
			Help: "1 while the newest release is refused and an older version is served."}),
		entries: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "wowgd_table_entries",
			Help: "Entries per table in the version being served."}, []string{"table"}),
	}
	reg.MustRegister(m.Requests, m.RateLimit, m.checks, m.lastCheckOK, m.published, m.gateFailures, m.rejected, m.entries)
	return m
}

func (m *Metrics) checked(err error) {
	if m == nil {
		return
	}
	if err != nil {
		m.checks.WithLabelValues("error").Inc()
	} else {
		m.checks.WithLabelValues("ok").Inc()
	}
}

func (m *Metrics) gateFailed() {
	if m != nil {
		m.gateFailures.Inc()
	}
}

func (m *Metrics) observe(s *Syncer) {
	if m == nil {
		return
	}
	if !s.st.LastCheckOK.IsZero() {
		m.lastCheckOK.Set(float64(s.st.LastCheckOK.Unix()))
	}
	m.rejected.Set(0)
	if s.st.Rejected != nil {
		m.rejected.Set(1)
	}
	if s.cur != nil {
		m.published.Set(float64(s.cur.PublishedAt.Unix()))
		m.entries.Reset()
		for n, t := range s.cur.Tables {
			m.entries.WithLabelValues(n).Set(float64(t.Entries))
		}
	}
}
