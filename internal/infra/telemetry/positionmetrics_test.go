package telemetry

import (
	"context"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestPositionMetrics(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	metrics, err := NewPositionMetrics(provider)
	if err != nil {
		t.Fatal(err)
	}
	queue, active := 7, int64(2)
	if err := metrics.ObserveState(func() int { return queue }, func() int64 { return active }); err != nil {
		t.Fatal(err)
	}
	metrics.PositionSaved(ctx)
	for _, result := range []string{"queued", "duplicate", "dropped"} {
		metrics.StaleCheck(ctx, result)
	}
	for _, result := range []string{"success", "error", "cancelled"} {
		metrics.PositionRequest(ctx, result)
	}
	metrics.PushDuration(ctx, 250*time.Millisecond, "success")
	metrics.PushDuration(ctx, 500*time.Millisecond, "error")
	metrics.RowsRead(ctx, 250)
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatal(err)
	}
	values := int64MetricValues(collected)
	for name, want := range map[string]int64{"tripgo.positions.saved": 1, "tripgo.stale_checks": 3, "tripgo.position_requests": 3, "tripgo.position_requests.queue.size": 7, "tripgo.position_requests.workers.active": 2} {
		if values[name] != want {
			t.Errorf("%s: expected %d, got %d", name, want, values[name])
		}
	}
	var durationCount, rowsCount uint64
	var durationSum float64
	var rowsSum int64
	labels := make(map[string]bool)
	for _, scope := range collected.ScopeMetrics {
		for _, item := range scope.Metrics {
			switch data := item.Data.(type) {
			case metricdata.Sum[int64]:
				for _, point := range data.DataPoints {
					if value, ok := point.Attributes.Value("result"); ok {
						labels[item.Name+"/"+value.AsString()] = true
					}
				}
			case metricdata.Histogram[float64]:
				if item.Unit != "s" {
					t.Errorf("duration must use seconds, got %s", item.Unit)
				}
				for _, point := range data.DataPoints {
					durationCount += point.Count
					durationSum += point.Sum
				}
			case metricdata.Histogram[int64]:
				for _, point := range data.DataPoints {
					rowsCount += point.Count
					rowsSum += point.Sum
				}
			}
		}
	}
	if durationCount != 2 || durationSum != 0.75 || rowsCount != 1 || rowsSum != 250 {
		t.Fatalf("unexpected histograms: duration=%d/%f rows=%d/%d", durationCount, durationSum, rowsCount, rowsSum)
	}
	for _, name := range []string{"tripgo.stale_checks/queued", "tripgo.stale_checks/duplicate", "tripgo.stale_checks/dropped", "tripgo.position_requests/success", "tripgo.position_requests/error", "tripgo.position_requests/cancelled"} {
		if !labels[name] {
			t.Errorf("missing series %s", name)
		}
	}
	queue, active = 0, 0
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatal(err)
	}
	values = int64MetricValues(collected)
	if values["tripgo.position_requests.queue.size"] != 0 || values["tripgo.position_requests.workers.active"] != 0 {
		t.Fatal("gauges retained stale state")
	}
}
