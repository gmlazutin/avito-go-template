package positions

import (
	"context"

	"github.com/google/uuid"
)

//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

// PushGateway is the worker's outbound port for requesting fresh coordinates.
type PushGateway interface {
	RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error
}
