package create_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	positioncreate "github.com/gmlazutin/avito-go-template/internal/usecase/trip/position/create"
)

type txKey struct{}

const (
	commitError   = "commit error"
	completedTrip = "completed"
	notFoundTrip  = "not found"
)

func TestExecute(t *testing.T) {
	t.Parallel()
	failure := errors.New("storage failed")
	for _, scenario := range []string{"success", notFoundTrip, completedTrip, "insert error", "timestamp error", commitError} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			repo := NewMocktripRepository(ctrl)
			tx := NewMocktxManager(ctrl)
			clock := NewMockclock(ctrl)
			pending := NewMockpendingRequests(ctrl)
			metrics := NewMockpositionMetrics(ctrl)
			now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
			id := uuid.New()
			trip, err := domaintrip.New(id, domaintrip.NewTrip{UserID: uuid.New(), DriverID: uuid.New()}, now)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == completedTrip {
				if err := trip.Finish(now); err != nil {
					t.Fatal(err)
				}
			}
			clock.EXPECT().Now().Return(now)
			txCtx := context.WithValue(context.Background(), txKey{}, true)
			tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, fn func(context.Context) error) error {
				if err := fn(txCtx); err != nil {
					return err
				}
				if scenario == commitError {
					return failure
				}
				return nil
			})
			getErr := error(nil)
			wantErr := error(nil)
			if scenario == notFoundTrip {
				getErr = domaintrip.ErrTripNotFound
				wantErr = getErr
			}
			repo.EXPECT().GetForUpdate(txCtx, id).Return(trip, getErr)
			point := domaintrip.Position{ID: 42, TripID: id, RecordedAt: now}
			if scenario == completedTrip {
				wantErr = domaintrip.ErrTripCompleted
			}
			if scenario != notFoundTrip && scenario != completedTrip {
				insertErr := error(nil)
				if scenario == "insert error" {
					insertErr = failure
					wantErr = failure
				}
				repo.EXPECT().CreatePosition(txCtx, gomock.Any()).DoAndReturn(func(_ context.Context, input domaintrip.Position) (domaintrip.Position, error) {
					if input.ID != 0 || input.TripID != id || !input.RecordedAt.Equal(now) {
						t.Errorf("unexpected point: %+v", input)
					}
					return point, insertErr
				})
				if insertErr == nil {
					updateErr := error(nil)
					if scenario == "timestamp error" {
						updateErr = failure
						wantErr = failure
					}
					repo.EXPECT().UpdateLastPositionAt(txCtx, id, now).Return(trip, updateErr)
				}
			}
			if scenario == commitError {
				wantErr = failure
			}
			if wantErr == nil {
				pending.EXPECT().Cancel(gomock.Any(), id)
				metrics.EXPECT().PositionSaved(gomock.Any())
			}
			result, err := positioncreate.New(repo, tx, clock, pending, metrics).Execute(context.Background(), id, domaintrip.Coordinates{}, now)
			if !errors.Is(err, wantErr) {
				t.Fatalf("expected %v, got %v", wantErr, err)
			}
			if wantErr == nil && result.ID != 42 {
				t.Fatalf("unexpected result %+v", result)
			}
			if wantErr != nil && result != (domaintrip.Position{}) {
				t.Fatal("failed transaction returned saved point")
			}
		})
	}
}

func TestValidationBeforeTransaction(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	repo := NewMocktripRepository(ctrl)
	tx := NewMocktxManager(ctrl)
	clock := NewMockclock(ctrl)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock.EXPECT().Now().Return(now)
	_, err := positioncreate.New(repo, tx, clock, NewMockpendingRequests(ctrl), NewMockpositionMetrics(ctrl)).Execute(context.Background(), uuid.New(), domaintrip.Coordinates{Latitude: 91}, now)
	var validation *domaintrip.ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("expected validation error, got %v", err)
	}
}
