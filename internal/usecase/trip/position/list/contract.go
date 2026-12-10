//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test
package list

import (
	"context"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

type tripRepository interface {
	Get(context.Context, uuid.UUID) (domaintrip.Trip, error)
	ListPositions(context.Context, uuid.UUID, domaintrip.PositionFilter) ([]domaintrip.Position, error)
}
