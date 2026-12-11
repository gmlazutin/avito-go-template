package trip

import (
	"time"

	"github.com/google/uuid"
)

type Position struct {
	ID          int64
	TripID      uuid.UUID
	Coordinates Coordinates
	RecordedAt  time.Time
}

func (t Trip) NeedsPosition(now time.Time, staleAfter time.Duration) bool {
	since := t.state.StartedAt
	if t.state.LastPositionAt != nil {
		since = *t.state.LastPositionAt
	}
	return t.state.Status == StatusActive && since.Before(now.Add(-staleAfter))
}

func (t Trip) CheckPositionAllowed() error {
	if t.state.Status != StatusActive {
		return ErrTripCompleted
	}
	return nil
}

func NewPosition(tripID uuid.UUID, coordinates Coordinates, recordedAt, now time.Time) (Position, error) {
	if tripID == uuid.Nil {
		return Position{}, validationError("trip_id", "must not be empty")
	}
	if err := validateCoordinates("coordinates", coordinates); err != nil {
		return Position{}, err
	}
	if recordedAt.IsZero() {
		return Position{}, validationError("recorded_at", "must not be empty")
	}
	if recordedAt.After(now.Add(time.Minute)) {
		return Position{}, validationError("recorded_at", "must not be more than one minute in the future")
	}
	return Position{TripID: tripID, Coordinates: coordinates, RecordedAt: recordedAt.UTC()}, nil
}

type PositionFilter struct {
	From  *time.Time
	To    *time.Time
	Limit uint64
}
