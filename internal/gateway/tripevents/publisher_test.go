package tripevents_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/gateway/tripevents"
	"github.com/gmlazutin/avito-go-template/internal/model"
)

//go:generate go tool mockgen -source publisher.go -destination mocks_test.go -package tripevents_test

func TestCompletedEvent(t *testing.T) {
	t.Parallel()
	id, user, driver := uuid.New(), uuid.New(), uuid.New()
	started := time.Now().UTC()
	trip, err := domaintrip.New(id, domaintrip.NewTrip{UserID: user, DriverID: driver, Price: 100}, started)
	if err != nil {
		t.Fatal(err)
	}
	finished := started.Add(time.Minute)
	if err := trip.Finish(finished); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		err  error
	}{
		{name: "ok"},
		{name: "error", err: errors.New("broker unavailable")},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			sender, metrics := NewMocksender(ctrl), NewMockmetrics(ctrl)
			sender.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg model.Message) error {
				var event struct {
					ID       uuid.UUID `json:"event_id"`
					Kind     string    `json:"event_type"`
					Trip     uuid.UUID `json:"trip_id"`
					User     uuid.UUID `json:"user_id"`
					Driver   uuid.UUID `json:"driver_id"`
					Price    int64     `json:"price"`
					Started  time.Time `json:"started_at"`
					Finished time.Time `json:"finished_at"`
					Occurred time.Time `json:"occurred_at"`
				}
				if err := json.Unmarshal(msg.Value, &event); err != nil {
					t.Fatal(err)
				}
				if event.ID == uuid.Nil || event.Kind != "trip.completed" || event.Trip != id || event.User != user || event.Driver != driver || event.Price != 100 || !event.Started.Equal(started) || !event.Finished.Equal(finished) || event.Occurred.IsZero() {
					t.Fatalf("invalid event: %+v", event)
				}
				headers := make(map[string]string)
				for _, header := range msg.Headers {
					headers[header.Key] = string(header.Value)
				}
				if msg.Topic != "trip.events.v1" || string(msg.Key) != id.String() || headers["event_id"] != event.ID.String() || headers["event_type"] != event.Kind || headers["content-type"] != "application/json" {
					t.Fatalf("unexpected record: %+v", msg)
				}
				return test.err
			})
			metrics.EXPECT().EventPublished(gomock.Any(), "trip.completed", test.name)
			if err := tripevents.New("trip.events.v1", sender, metrics).TripCompleted(t.Context(), trip); !errors.Is(err, test.err) {
				t.Fatalf("publish error: %v", err)
			}
		})
	}
}
