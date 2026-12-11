package kafka

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/gmlazutin/avito-go-template/internal/model"
)

const (
	maxPollRecords   = 8
	pollFailurePause = 500 * time.Millisecond
)

type handler interface {
	Handle(context.Context, model.Message) error
}

type Consumer struct {
	client  *kgo.Client
	handler handler
	timeout time.Duration
	logger  *slog.Logger
	tracer  trace.Tracer
}

func NewConsumer(brokers []string, topic, group string, timeout time.Duration, handler handler, logger *slog.Logger, tracer trace.Tracer) (*Consumer, error) {
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumerGroup(group), kgo.ConsumeTopics(topic),
		kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		return nil, fmt.Errorf("create Kafka consumer: %w", err)
	}
	return &Consumer{client: client, handler: handler, timeout: timeout, logger: logger, tracer: tracer}, nil
}

func (c *Consumer) Run(pollCtx, workCtx context.Context) {
	c.logger.InfoContext(pollCtx, "Kafka consumer started")
	defer c.logger.InfoContext(workCtx, "Kafka consumer stopped")
	for pollCtx.Err() == nil {
		fetches := c.client.PollRecords(pollCtx, maxPollRecords)
		if fetches.IsClientClosed() {
			return
		}
		failed := c.handleBatch(pollCtx, workCtx, fetches)
		c.client.AllowRebalance()
		if failed && pollCtx.Err() == nil {
			timer := time.NewTimer(pollFailurePause)
			select {
			case <-timer.C:
			case <-pollCtx.Done():
			}
			timer.Stop()
		}
	}
}

type partitionResult struct {
	first     *kgo.Record
	committed *kgo.Record
	retry     *kgo.Record
}

func (c *Consumer) handleBatch(pollCtx, workCtx context.Context, fetches kgo.Fetches) bool {
	partitionsByID := make(map[int32][]*kgo.Record)
	for record := range fetches.RecordsAll() {
		partitionsByID[record.Partition] = append(partitionsByID[record.Partition], record)
	}
	var wg sync.WaitGroup
	results := make(chan partitionResult, len(partitionsByID))
	for _, records := range partitionsByID {
		wg.Go(func() { results <- c.handlePartition(pollCtx, workCtx, records) })
	}
	wg.Wait()
	close(results)

	commit := make([]*kgo.Record, 0, maxPollRecords)
	var partitions []partitionResult
	for result := range results {
		partitions = append(partitions, result)
		if result.committed != nil {
			commit = append(commit, result.committed)
		}
	}
	failed := false
	for _, failure := range fetches.Errors() {
		if pollCtx.Err() == nil {
			failed = true
			c.logger.WarnContext(workCtx, "Kafka fetch failed", "topic", failure.Topic, "partition", failure.Partition, "error", failure.Err)
		}
	}
	commitFailed := c.commit(workCtx, commit)
	rewind := make(map[string]map[int32]kgo.EpochOffset)
	for _, part := range partitions {
		record := part.retry
		if commitFailed {
			record = part.first
		}
		if record == nil {
			continue
		}
		failed = true
		if rewind[record.Topic] == nil {
			rewind[record.Topic] = make(map[int32]kgo.EpochOffset)
		}
		rewind[record.Topic][record.Partition] = kgo.EpochOffset{Epoch: record.LeaderEpoch, Offset: record.Offset}
	}
	if len(rewind) > 0 && pollCtx.Err() == nil {
		c.client.SetOffsets(rewind)
	}
	return failed
}

func (c *Consumer) commit(ctx context.Context, records []*kgo.Record) bool {
	if len(records) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	if err := c.client.CommitRecords(ctx, records...); err != nil {
		c.logger.ErrorContext(ctx, "commit Kafka offsets failed", "error", err)
		return true
	}
	return false
}

func (c *Consumer) handlePartition(pollCtx, workCtx context.Context, records []*kgo.Record) partitionResult {
	result := partitionResult{first: records[0]}
	for _, record := range records {
		if pollCtx.Err() != nil {
			result.retry = record
			break
		}
		if err := c.handle(workCtx, record); err != nil {
			c.logger.ErrorContext(workCtx, "Kafka command left uncommitted", "topic", record.Topic, "partition", record.Partition, "offset", record.Offset, "error", err)
			result.retry = record
			break
		}
		result.committed = record
	}
	return result
}

func (c *Consumer) handle(ctx context.Context, record *kgo.Record) error {
	ctx, span := c.tracer.Start(ctx, "consume", trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	defer span.End()

	msg := model.Message{Topic: record.Topic, Key: record.Key, Value: record.Value, Partition: record.Partition, Offset: record.Offset, Headers: make([]model.MessageHeader, 0, len(record.Headers))}
	for _, header := range record.Headers {
		msg.Headers = append(msg.Headers, model.MessageHeader{Key: header.Key, Value: header.Value})
	}
	err := c.handler.Handle(ctx, msg)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "Kafka consume failed")
	}
	return err
}

func (c *Consumer) Close(ctx context.Context) error {
	c.client.AllowRebalance()
	err := c.client.LeaveGroupContext(ctx)
	c.client.Close()
	return err
}
