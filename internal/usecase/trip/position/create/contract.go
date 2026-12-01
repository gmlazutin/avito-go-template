//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test
package create

import (
	"context"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

type tripRepository interface {
	GetForUpdate(context.Context, uuid.UUID) (domaintrip.Trip, error)
	CreatePosition(context.Context, domaintrip.Position) (domaintrip.Position, error)
	UpdateLastPositionAt(context.Context, uuid.UUID, time.Time) (domaintrip.Trip, error)
}
type (
	txManager interface {
		Do(context.Context, func(context.Context) error) error
	}
	clock           interface{ Now() time.Time }
	pendingRequests interface {
		Cancel(context.Context, uuid.UUID)
	}
	positionMetrics interface{ PositionSaved(context.Context) }
)
