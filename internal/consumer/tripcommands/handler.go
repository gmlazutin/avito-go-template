package tripcommands

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/model"
)

type createTrip interface {
	Execute(context.Context, uuid.UUID, domaintrip.NewTrip) (bool, error)
}

type publisher interface {
	Publish(context.Context, model.Message) error
}

type metrics interface {
	CommandConsumed(context.Context, string)
}

type Handler struct {
	create    createTrip
	publisher publisher
	metrics   metrics
	logger    *slog.Logger
	dlq       string
	timeout   time.Duration
}

func New(create createTrip, publisher publisher, metrics metrics, logger *slog.Logger, dlq string, timeout time.Duration) *Handler {
	return &Handler{create: create, publisher: publisher, metrics: metrics, logger: logger, dlq: dlq, timeout: timeout}
}

type coordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

type command struct {
	ID       uuid.UUID    `json:"command_id"`
	UserID   uuid.UUID    `json:"user_id"`
	DriverID uuid.UUID    `json:"driver_id"`
	Start    *coordinates `json:"start_point"`
	End      *coordinates `json:"end_point"`
	Price    *int64       `json:"price"`
	IssuedAt time.Time    `json:"issued_at"`
}

func (h *Handler) Handle(ctx context.Context, msg model.Message) error {
	id, trip, err := decode(msg.Value)
	if err != nil {
		return h.deadLetter(ctx, msg, "invalid_command", err)
	}

	workCtx, cancel := context.WithTimeout(ctx, h.timeout)
	created, err := h.create.Execute(workCtx, id, trip)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return h.deadLetter(ctx, msg, "processing_failed", err)
	}
	result := "ok"
	if !created {
		result = "duplicate"
	}
	h.metrics.CommandConsumed(ctx, result)
	return nil
}

func decode(value []byte) (uuid.UUID, domaintrip.NewTrip, error) {
	var cmd command
	if err := json.Unmarshal(value, &cmd); err != nil {
		return uuid.Nil, domaintrip.NewTrip{}, fmt.Errorf("decode trip command: %w", err)
	}
	if cmd.ID == uuid.Nil || cmd.UserID == uuid.Nil || cmd.DriverID == uuid.Nil || cmd.IssuedAt.IsZero() || cmd.Price == nil || !cmd.Start.complete() || !cmd.End.complete() {
		return uuid.Nil, domaintrip.NewTrip{}, fmt.Errorf("trip command is missing required fields")
	}
	return cmd.ID, domaintrip.NewTrip{
		UserID: cmd.UserID, DriverID: cmd.DriverID, Price: *cmd.Price,
		StartPoint: domaintrip.Coordinates{Latitude: *cmd.Start.Latitude, Longitude: *cmd.Start.Longitude},
		EndPoint:   domaintrip.Coordinates{Latitude: *cmd.End.Latitude, Longitude: *cmd.End.Longitude},
	}, nil
}

func (c *coordinates) complete() bool { return c != nil && c.Latitude != nil && c.Longitude != nil }

func (h *Handler) deadLetter(ctx context.Context, original model.Message, reason string, cause error) error {
	headers := make([]model.MessageHeader, 0, len(original.Headers)+6)
	headers = append(headers, original.Headers...)
	headers = append(headers,
		model.MessageHeader{Key: "dlq.reason", Value: []byte(reason)},
		model.MessageHeader{Key: "dlq.error", Value: []byte(cause.Error())},
		model.MessageHeader{Key: "dlq.original_topic", Value: []byte(original.Topic)},
		model.MessageHeader{Key: "dlq.original_partition", Value: []byte(strconv.FormatInt(int64(original.Partition), 10))},
		model.MessageHeader{Key: "dlq.original_offset", Value: []byte(strconv.FormatInt(original.Offset, 10))},
		model.MessageHeader{Key: "dlq.occurred_at", Value: []byte(time.Now().UTC().Format(time.RFC3339Nano))},
	)
	if err := h.publisher.Publish(ctx, model.Message{Topic: h.dlq, Key: original.Key, Value: original.Value, Headers: headers}); err != nil {
		return fmt.Errorf("publish command to DLQ: %w", err)
	}
	h.logger.ErrorContext(ctx, "trip command sent to DLQ", "topic", original.Topic, "partition", original.Partition, "offset", original.Offset, "reason", reason, "error", cause)
	h.metrics.CommandConsumed(ctx, "dlq")
	return nil
}
