package telemetry

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type PositionMetrics struct {
	meter    metric.Meter
	saved    metric.Int64Counter
	checks   metric.Int64Counter
	requests metric.Int64Counter
	duration metric.Float64Histogram
	rows     metric.Int64Histogram
}

func NewPositionMetrics(provider metric.MeterProvider) (*PositionMetrics, error) {
	meter := provider.Meter("trip-service/positions")
	saved, err := meter.Int64Counter("tripgo.positions.saved", metric.WithUnit("{position}"))
	if err != nil {
		return nil, fmt.Errorf("create saved positions counter: %w", err)
	}
	checks, err := meter.Int64Counter("tripgo.stale_checks", metric.WithUnit("{trip}"))
	if err != nil {
		return nil, fmt.Errorf("create stale checks counter: %w", err)
	}
	requests, err := meter.Int64Counter("tripgo.position_requests", metric.WithUnit("{request}"))
	if err != nil {
		return nil, fmt.Errorf("create position requests counter: %w", err)
	}
	duration, err := meter.Float64Histogram("tripgo.position_requests.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create position request duration: %w", err)
	}
	rows, err := meter.Int64Histogram("tripgo.stale_checks.rows_read", metric.WithUnit("{row}"))
	if err != nil {
		return nil, fmt.Errorf("create stale checks rows histogram: %w", err)
	}
	return &PositionMetrics{meter: meter, saved: saved, checks: checks, requests: requests, duration: duration, rows: rows}, nil
}

func (m *PositionMetrics) ObserveState(queueSize func() int, activeWorkers func() int64) error {
	if _, err := m.meter.Int64ObservableGauge("tripgo.position_requests.queue.size", metric.WithUnit("{task}"), metric.WithInt64Callback(func(_ context.Context, observer metric.Int64Observer) error {
		observer.Observe(int64(queueSize()))
		return nil
	})); err != nil {
		return fmt.Errorf("create position queue gauge: %w", err)
	}
	if _, err := m.meter.Int64ObservableGauge("tripgo.position_requests.workers.active", metric.WithUnit("{worker}"), metric.WithInt64Callback(func(_ context.Context, observer metric.Int64Observer) error {
		observer.Observe(activeWorkers())
		return nil
	})); err != nil {
		return fmt.Errorf("create active position workers gauge: %w", err)
	}
	return nil
}

func (m *PositionMetrics) PositionSaved(ctx context.Context) { m.saved.Add(ctx, 1) }
func (m *PositionMetrics) StaleCheck(ctx context.Context, result string) {
	m.checks.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

func (m *PositionMetrics) PositionRequest(ctx context.Context, result string) {
	m.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}
func (m *PositionMetrics) RowsRead(ctx context.Context, rows int64) { m.rows.Record(ctx, rows) }
func (m *PositionMetrics) PushDuration(ctx context.Context, duration time.Duration, result string) {
	m.duration.Record(ctx, duration.Seconds(), metric.WithAttributes(attribute.String("result", result)))
}
