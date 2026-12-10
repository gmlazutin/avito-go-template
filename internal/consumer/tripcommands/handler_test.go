package tripcommands_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"go.uber.org/mock/gomock"

	"github.com/gmlazutin/avito-go-template/internal/consumer/tripcommands"
	"github.com/gmlazutin/avito-go-template/internal/model"
)

//go:generate go tool mockgen -source handler.go -destination mocks_test.go -package tripcommands_test

func TestMalformedCommandDLQ(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "publish succeeds"},
		{name: "publish fails", err: errors.New("broker unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			out, metrics := NewMockpublisher(ctrl), NewMockmetrics(ctrl)
			input := model.Message{Topic: "trip.commands.v1", Key: []byte("driver"), Value: []byte("{broken"), Partition: 2, Offset: 10, Headers: []model.MessageHeader{{Key: "content-type", Value: []byte("application/json")}}}
			out.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg model.Message) error {
				if msg.Topic != "trip.commands.v1.dlq" || string(msg.Key) != string(input.Key) || string(msg.Value) != string(input.Value) {
					t.Fatalf("message changed: %+v", msg)
				}
				got := make(map[string]string)
				for _, header := range msg.Headers {
					got[header.Key] = string(header.Value)
				}
				for k, v := range map[string]string{"content-type": "application/json", "dlq.reason": "invalid_command", "dlq.original_topic": input.Topic, "dlq.original_partition": "2", "dlq.original_offset": "10"} {
					if got[k] != v {
						t.Errorf("%s: got %q, want %q", k, got[k], v)
					}
				}
				if got["dlq.error"] == "" {
					t.Error("empty failure detail")
				}
				if _, err := time.Parse(time.RFC3339Nano, got["dlq.occurred_at"]); err != nil {
					t.Error(err)
				}
				return tc.err
			})
			if tc.err == nil {
				metrics.EXPECT().CommandConsumed(gomock.Any(), "dlq")
			}
			h := tripcommands.New(NewMockcreateTrip(ctrl), out, metrics, slog.New(slog.NewTextHandler(io.Discard, nil)), "trip.commands.v1.dlq", time.Second)
			if err := h.Handle(t.Context(), input); !errors.Is(err, tc.err) {
				t.Fatalf("return error: %v", err)
			}
		})
	}
}
