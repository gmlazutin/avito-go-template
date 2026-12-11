package tripevents

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/model"
)

const eventType = "trip.completed"

type sender interface {
	Publish(context.Context, model.Message) error
}

type metrics interface {
	EventPublished(context.Context, string, string)
}

type Publisher struct {
	topic   string
	sender  sender
	metrics metrics
}

func New(topic string, sender sender, metrics metrics) *Publisher {
	return &Publisher{topic: topic, sender: sender, metrics: metrics}
}

type completedEvent struct {
	EventID    uuid.UUID `json:"event_id"`
	EventType  string    `json:"event_type"`
	TripID     uuid.UUID `json:"trip_id"`
	UserID     uuid.UUID `json:"user_id"`
	DriverID   uuid.UUID `json:"driver_id"`
	Price      int64     `json:"price"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
}

func (p *Publisher) TripCompleted(ctx context.Context, trip domaintrip.Trip) error {
	err := p.publishCompleted(ctx, trip)
	result := "ok"
	if err != nil {
		result = "error"
	}
	p.metrics.EventPublished(ctx, eventType, result)
	return err
}

func (p *Publisher) publishCompleted(ctx context.Context, trip domaintrip.Trip) error {
	state := trip.State()
	if state.Status != domaintrip.StatusCompleted || state.FinishedAt == nil {
		return fmt.Errorf("trip %s is not completed", state.ID)
	}
	event := completedEvent{
		EventID: uuid.New(), EventType: eventType, TripID: state.ID, UserID: state.UserID, DriverID: state.DriverID, Price: state.Price,
		StartedAt: state.StartedAt.UTC(), FinishedAt: state.FinishedAt.UTC(), OccurredAt: time.Now().UTC(),
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode trip completed: %w", err)
	}
	return p.sender.Publish(ctx, model.Message{
		Topic: p.topic, Key: []byte(event.TripID.String()), Value: payload,
		Headers: []model.MessageHeader{
			{Key: "event_type", Value: []byte(eventType)},
			{Key: "event_id", Value: []byte(event.EventID.String())},
			{Key: "content-type", Value: []byte("application/json")},
		},
	})
}
