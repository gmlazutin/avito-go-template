package finish_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"go.uber.org/mock/gomock"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/usecase/trip/finish"
)

//go:generate go tool mockgen -source publishing.go -destination publisher_mock_test.go -package finish_test

func TestBrokerFailureDoesNotFailFinish(t *testing.T) {
	t.Parallel()
	deps := newFixture(t, activeTrip(t))
	id := deps.value.State().ID
	previous := string(domaintrip.StatusActive)
	publisher := NewMockpublisher(gomock.NewController(t))
	committed := false
	deps.txManager.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		err := fn(ctx)
		committed = err == nil
		return err
	})
	deps.repository.EXPECT().GetForUpdate(gomock.Any(), id).Return(deps.value, nil)
	deps.repository.EXPECT().Update(gomock.Any(), gomock.Any(), deps.now).DoAndReturn(func(_ context.Context, completed domaintrip.Trip, _ time.Time) (domaintrip.Trip, error) {
		return completed, nil
	})
	deps.repository.EXPECT().AddStatusHistory(gomock.Any(), id, &previous, string(domaintrip.StatusCompleted), "trip finished").Return(nil)
	deps.metrics.EXPECT().TripCompleted(gomock.Any())
	deps.logger.EXPECT().LogAttrs(gomock.Any(), slog.LevelInfo, "trip completed", gomock.Any())
	publisher.EXPECT().TripCompleted(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, trip domaintrip.Trip) error {
		if !committed || trip.State().Status != domaintrip.StatusCompleted {
			t.Fatal("published before transaction committed")
		}
		return errors.New("broker unavailable")
	})
	deps.logger.EXPECT().LogAttrs(gomock.Any(), slog.LevelError, "publish trip completed failed", gomock.Any(), gomock.Any())
	result, err := finish.NewPublishing(deps.useCase, publisher).Execute(t.Context(), id)
	if err != nil || result.State().Status != domaintrip.StatusCompleted {
		t.Fatalf("finish: %v, %v", result, err)
	}
}
