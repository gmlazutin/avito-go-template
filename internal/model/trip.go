package model

import (
	"time"

	"github.com/google/uuid"
)

// StaleTrip is the minimal snapshot needed to schedule a position request.
type StaleTrip struct {
	TripID     uuid.UUID
	DriverID   uuid.UUID
	StaleSince time.Time
}

type CreateTripIdempotency struct {
	RequestHash []byte
	TripID      uuid.UUID
}
