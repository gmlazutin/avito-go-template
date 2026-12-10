package list_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	positionlist "github.com/gmlazutin/avito-go-template/internal/usecase/trip/position/list"
)

func TestExecute(t *testing.T) {
	t.Parallel()
	failure := errors.New("database failed")
	for _, scenario := range []string{"completed route", "empty", "missing", "get error", "list error"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			repo := NewMocktripRepository(ctrl)
			id := uuid.New()
			now := time.Now()
			trip, err := domaintrip.New(id, domaintrip.NewTrip{UserID: uuid.New(), DriverID: uuid.New()}, now)
			if err != nil {
				t.Fatal(err)
			}
			if err := trip.Finish(now); err != nil {
				t.Fatal(err)
			}
			wantErr := error(nil)
			if scenario == "missing" {
				wantErr = domaintrip.ErrTripNotFound
			}
			if scenario == "get error" {
				wantErr = failure
			}
			repo.EXPECT().Get(gomock.Any(), id).Return(trip, wantErr)
			points := []domaintrip.Position{{ID: 1, TripID: id, RecordedAt: now}}
			if wantErr == nil {
				if scenario == "empty" {
					points = nil
				}
				if scenario == "list error" {
					wantErr = failure
				}
				repo.EXPECT().ListPositions(gomock.Any(), id, domaintrip.PositionFilter{}).Return(points, wantErr)
			}
			result, err := positionlist.New(repo).Execute(context.Background(), id, domaintrip.PositionFilter{})
			if !errors.Is(err, wantErr) {
				t.Fatalf("expected %v, got %v", wantErr, err)
			}
			if err == nil && result == nil {
				t.Fatal("nil route")
			}
			if err == nil && len(result) != len(points) {
				t.Fatalf("unexpected route: %+v", result)
			}
		})
	}
}

func TestExecuteRejectsReversedRange(t *testing.T) {
	t.Parallel()
	repo := NewMocktripRepository(gomock.NewController(t))
	from := time.Now()
	to := from.Add(-time.Hour)
	_, err := positionlist.New(repo).Execute(t.Context(), uuid.New(), domaintrip.PositionFilter{From: &from, To: &to})
	var invalid *domaintrip.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != "to" {
		t.Fatalf("expected validation error for to, got %v", err)
	}
}
