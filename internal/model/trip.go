package model

import (
	"time"

	"github.com/google/uuid"
)

type StaleTrip struct {
	TripID     uuid.UUID
	DriverID   uuid.UUID
	StaleSince time.Time
}

type CreateTripIdempotency struct {
	RequestHash []byte
	TripID      uuid.UUID
}
