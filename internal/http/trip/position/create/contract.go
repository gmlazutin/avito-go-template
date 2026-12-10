//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test
package create

import (
	"context"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

type useCase interface {
	Execute(context.Context, uuid.UUID, domaintrip.Coordinates, time.Time) (domaintrip.Position, error)
}
