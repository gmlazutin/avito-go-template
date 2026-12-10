package telemetry

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type KafkaMetrics struct {
	meter           metric.Meter
	published       metric.Int64Counter
	consumed        metric.Int64Counter
	publishDuration metric.Float64Histogram
}

func NewKafkaMetrics(provider metric.MeterProvider) (*KafkaMetrics, error) {
	meter := provider.Meter("trip-service/kafka")
	published, err := meter.Int64Counter("tripgo.events.published")
	if err != nil {
		return nil, fmt.Errorf("create published counter: %w", err)
	}
	consumed, err := meter.Int64Counter("tripgo.commands.consumed")
	if err != nil {
		return nil, fmt.Errorf("create consumed counter: %w", err)
	}
	duration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create publish duration: %w", err)
	}
	return &KafkaMetrics{meter: meter, published: published, consumed: consumed, publishDuration: duration}, nil
}

func (m *KafkaMetrics) ObserveLag(lag func(context.Context) (int64, error)) error {
	_, err := m.meter.Int64ObservableGauge("tripgo.consumer.lag", metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
		value, err := lag(ctx)
		if err == nil {
			o.Observe(value)
		}
		return nil
	}))
	if err != nil {
		return fmt.Errorf("create group lag gauge: %w", err)
	}
	return nil
}

func (m *KafkaMetrics) EventPublished(ctx context.Context, eventType, result string) {
	m.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", eventType), attribute.String("result", result)))
}

func (m *KafkaMetrics) CommandConsumed(ctx context.Context, result string) {
	m.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

func (m *KafkaMetrics) PublishDuration(ctx context.Context, topic string, elapsed time.Duration) {
	m.publishDuration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(attribute.String("messaging.destination.name", topic)))
}
