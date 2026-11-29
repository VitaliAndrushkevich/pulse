package discovery

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
)

var resourceStates = []string{stateNew, stateIgnored, stateMonitored, stateVanished}

// Metrics exposes discovery counters. A nil *Metrics is a no-op.
type Metrics struct {
	scans     *prometheus.CounterVec
	resources *prometheus.GaugeVec
	pruned    prometheus.Counter
}

// NewMetrics registers pulse_discovery_scans_total{outcome} and
// pulse_discovery_resources{state}.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		scans: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "pulse_discovery_scans_total", Help: "Completed discovery scans by outcome (ok, partial, error).",
		}, []string{"outcome"}),
		resources: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "pulse_discovery_resources", Help: "Discovered load balancer listeners by state.",
		}, []string{"state"}),
		pruned: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pulse_discovery_resources_pruned_total", Help: "Stale vanished discovered resources deleted after successful scans.",
		}),
	}
	for _, o := range []string{"ok", "partial", "error"} {
		m.scans.WithLabelValues(o)
	}
	for _, s := range resourceStates {
		m.resources.WithLabelValues(s).Set(0)
	}
	reg.MustRegister(m.scans, m.resources, m.pruned)
	return m
}

func (m *Metrics) observeScan(outcome string) {
	if m == nil {
		return
	}
	m.scans.WithLabelValues(outcome).Inc()
}

func (m *Metrics) observePruned(n int) {
	if m == nil || n <= 0 {
		return
	}
	m.pruned.Add(float64(n))
}

func (m *Metrics) refresh(ctx context.Context, st ScanStore) {
	if m == nil {
		return
	}
	rows, err := st.CountDiscoveredResourcesByState(ctx)
	if err != nil {
		return
	}
	counts := map[string]float64{}
	for _, r := range rows {
		counts[r.State] = float64(r.Total)
	}
	for _, s := range resourceStates {
		m.resources.WithLabelValues(s).Set(counts[s])
	}
}
