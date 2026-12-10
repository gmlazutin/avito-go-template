package kafka

import (
	"context"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/gmlazutin/avito-go-template/internal/model"
)

type publishMetrics interface {
	PublishDuration(context.Context, string, time.Duration)
}

type Publisher struct {
	client  *kgo.Client
	admin   *kadm.Client
	timeout time.Duration
	tracer  trace.Tracer
	metrics publishMetrics
}

func NewPublisher(brokers []string, timeout time.Duration, tracer trace.Tracer, metrics publishMetrics) (*Publisher, error) {
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.RecordRetries(0), kgo.RecordDeliveryTimeout(timeout))
	if err != nil {
		return nil, fmt.Errorf("create Kafka producer: %w", err)
	}
	return &Publisher{client: client, admin: kadm.NewClient(client), timeout: timeout, tracer: tracer, metrics: metrics}, nil
}

func (p *Publisher) Publish(ctx context.Context, msg model.Message) error {
	ctx, span := p.tracer.Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(attribute.String("messaging.destination.name", msg.Topic)))
	defer span.End()

	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	record := &kgo.Record{Topic: msg.Topic, Key: msg.Key, Value: msg.Value}
	for _, header := range msg.Headers {
		record.Headers = append(record.Headers, kgo.RecordHeader{Key: header.Key, Value: header.Value})
	}
	started := time.Now()
	err := p.client.ProduceSync(ctx, record).FirstErr()
	p.metrics.PublishDuration(ctx, msg.Topic, time.Since(started))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "Kafka publish failed")
		return fmt.Errorf("publish to %s: %w", msg.Topic, err)
	}
	return nil
}

func (p *Publisher) GroupLag(ctx context.Context, group, topic string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	groups, err := p.admin.Lag(ctx, group)
	if err != nil {
		return 0, err
	}
	state, ok := groups[group]
	if !ok {
		return 0, nil
	}
	if err := state.Error(); err != nil {
		return 0, err
	}
	var lag int64
	for _, part := range state.Lag[topic] {
		if part.Err != nil {
			return 0, part.Err
		}
		if part.Lag > 0 {
			lag += part.Lag
		}
	}
	return lag, nil
}

func (p *Publisher) Close() { p.client.Close() }
