package trip

import (
	"time"

	"github.com/google/uuid"
)

// Position is a recorded route point. ID is assigned by the database on insert.
type Position struct {
	ID          int64
	TripID      uuid.UUID
	Coordinates Coordinates
	RecordedAt  time.Time
}

// CheckPositionAllowed keeps the rule for accepting route points in the domain.
func (t Trip) CheckPositionAllowed() error {
	if t.state.Status != StatusActive {
		return ErrTripCompleted
	}
	return nil
}

// NewPosition validates device data against the caller's clock.
// Old points are allowed: devices may upload their offline history.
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
