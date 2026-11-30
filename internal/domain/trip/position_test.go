package trip_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

const (
	positionLatitudeField  = "coordinates.latitude"
	positionLongitudeField = "coordinates.longitude"
)

func TestPositionAllowedOnlyWhileActive(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	trip, err := domaintrip.New(uuid.New(), domaintrip.NewTrip{UserID: uuid.New(), DriverID: uuid.New()}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := trip.CheckPositionAllowed(); err != nil {
		t.Fatalf("active trip: %v", err)
	}
	if err := trip.Finish(now); err != nil {
		t.Fatal(err)
	}
	if err := trip.CheckPositionAllowed(); !errors.Is(err, domaintrip.ErrTripCompleted) {
		t.Fatalf("completed trip: %v", err)
	}
}

func TestNewPosition(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	tripID := uuid.New()
	cases := []struct {
		name        string
		tripID      uuid.UUID
		coordinates domaintrip.Coordinates
		recordedAt  time.Time
		field       string
	}{
		{name: "zero coordinates", tripID: tripID, recordedAt: now},
		{name: "minimum coordinates", tripID: tripID, coordinates: domaintrip.Coordinates{Latitude: -90, Longitude: -180}, recordedAt: now},
		{name: "maximum coordinates", tripID: tripID, coordinates: domaintrip.Coordinates{Latitude: 90, Longitude: 180}, recordedAt: now},
		{name: "old offline point", tripID: tripID, recordedAt: now.Add(-24 * time.Hour)},
		{name: "exact future boundary", tripID: tripID, recordedAt: now.Add(time.Minute)},
		{name: "timezone normalized", tripID: tripID, recordedAt: now.In(time.FixedZone("device", 3*60*60))},
		{name: "empty trip", recordedAt: now, field: "trip_id"},
		{name: "missing time", tripID: tripID, field: "recorded_at"},
		{name: "future point", tripID: tripID, recordedAt: now.Add(time.Minute + time.Nanosecond), field: "recorded_at"},
		{name: "latitude too low", tripID: tripID, coordinates: domaintrip.Coordinates{Latitude: -90.001}, recordedAt: now, field: positionLatitudeField},
		{name: "latitude too high", tripID: tripID, coordinates: domaintrip.Coordinates{Latitude: 90.001}, recordedAt: now, field: positionLatitudeField},
		{name: "longitude too low", tripID: tripID, coordinates: domaintrip.Coordinates{Longitude: -180.001}, recordedAt: now, field: positionLongitudeField},
		{name: "longitude too high", tripID: tripID, coordinates: domaintrip.Coordinates{Longitude: 180.001}, recordedAt: now, field: positionLongitudeField},
		{name: "nan latitude", tripID: tripID, coordinates: domaintrip.Coordinates{Latitude: math.NaN()}, recordedAt: now, field: positionLatitudeField},
		{name: "infinite latitude", tripID: tripID, coordinates: domaintrip.Coordinates{Latitude: math.Inf(1)}, recordedAt: now, field: positionLatitudeField},
		{name: "nan longitude", tripID: tripID, coordinates: domaintrip.Coordinates{Longitude: math.NaN()}, recordedAt: now, field: positionLongitudeField},
		{name: "infinite longitude", tripID: tripID, coordinates: domaintrip.Coordinates{Longitude: math.Inf(-1)}, recordedAt: now, field: positionLongitudeField},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			point, err := domaintrip.NewPosition(tc.tripID, tc.coordinates, tc.recordedAt, now)
			if tc.field != "" {
				var validationErr *domaintrip.ValidationError
				if !errors.As(err, &validationErr) || validationErr.Field != tc.field {
					t.Fatalf("expected validation error for %s, got %v", tc.field, err)
				}
				if point != (domaintrip.Position{}) {
					t.Fatal("invalid input returned a point")
				}
				return
			}
			if err != nil {
				t.Fatalf("create position: %v", err)
			}
			if point.ID != 0 || point.TripID != tripID || point.Coordinates != tc.coordinates ||
				!point.RecordedAt.Equal(tc.recordedAt) || point.RecordedAt.Location() != time.UTC {
				t.Fatalf("unexpected position: %+v", point)
			}
		})
	}
}
