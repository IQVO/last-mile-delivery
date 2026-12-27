package telemetry_test

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/telemetry"
)

func TestOfferMetrics(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })

	metrics, err := telemetry.NewOfferMetrics()
	if err != nil {
		t.Fatalf("NewOfferMetrics: %v", err)
	}
	ctx := context.Background()
	metrics.OfferClosed(ctx, "declined")
	metrics.RouteUncovered(ctx, "EXHAUSTED")
	metrics.PlanToAccept(ctx, 90*time.Second)

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := measured(collected)
	for name, want := range map[string]float64{
		"last_mile_delivery.route_offers outcome=declined":     1,
		"last_mile_delivery.routes_uncovered reason=EXHAUSTED": 1,
		"last_mile_delivery.route.plan_to_accept":              90,
	} {
		if got[name] != want {
			t.Errorf("%s = %v, want %v (all: %v)", name, got[name], want, got)
		}
	}
}

// measured flattens the collected instruments: counters by name and attribute,
// histograms by name and sum.
func measured(collected metricdata.ResourceMetrics) map[string]float64 {
	got := map[string]float64{}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				addCounter(got, m.Name, data)
			case metricdata.Histogram[float64]:
				for _, p := range data.DataPoints {
					got[m.Name] = p.Sum
				}
			}
		}
	}
	return got
}

func addCounter(got map[string]float64, name string, data metricdata.Sum[int64]) {
	for _, p := range data.DataPoints {
		for _, kv := range p.Attributes.ToSlice() {
			got[name+" "+string(kv.Key)+"="+kv.Value.AsString()] = float64(p.Value)
		}
	}
}
