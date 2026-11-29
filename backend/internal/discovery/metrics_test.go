package discovery

import (
	"context"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

type countStore struct {
	*svcStore
	rows []db.CountDiscoveredResourcesByStateRow
}

func (c countStore) CountDiscoveredResourcesByState(context.Context) ([]db.CountDiscoveredResourcesByStateRow, error) {
	return c.rows, nil
}

func TestMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	m.observeScan("ok")
	m.observeScan("ok")
	m.observeScan("error")
	if got := counterValue(t, m.scans.WithLabelValues("ok")); got != 2 {
		t.Fatalf("ok=%v", got)
	}
	st := countStore{svcStore: newSvcStore(), rows: []db.CountDiscoveredResourcesByStateRow{{State: "monitored", Total: 3}, {State: "new", Total: 1}}}
	m.refresh(context.Background(), st)
	if gaugeValue(t, m.resources.WithLabelValues("monitored")) != 3 || gaugeValue(t, m.resources.WithLabelValues("vanished")) != 0 {
		t.Fatal("gauges not refreshed")
	}
	m.observePruned(3)
	m.observePruned(0)
	if got := counterValue(t, m.pruned); got != 3 {
		t.Fatalf("pruned=%v", got)
	}
	var nilM *Metrics
	nilM.observePruned(1)
	nilM.observeScan("ok")
	nilM.refresh(context.Background(), st)
}

func counterValue(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	if err := c.Write(&m); err != nil {
		t.Fatal(err)
	}
	return m.GetCounter().GetValue()
}

func gaugeValue(t *testing.T, g prometheus.Gauge) float64 {
	t.Helper()
	var m dto.Metric
	if err := g.Write(&m); err != nil {
		t.Fatal(err)
	}
	return m.GetGauge().GetValue()
}
