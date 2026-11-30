package positions

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/model"
)

//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

type PushGateway interface {
	RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error
}

type tripRepository interface {
	ScanStale(context.Context, time.Time, time.Duration, int, func([]model.StaleTrip) bool) error
	Get(context.Context, uuid.UUID) (domaintrip.Trip, error)
}

type Ticker interface {
	C() <-chan time.Time
	Stop()
}

type clock interface {
	Now() time.Time
	NewTicker(time.Duration) Ticker
}

type logger interface {
	LogAttrs(context.Context, slog.Level, string, ...slog.Attr)
}

type metrics interface {
	StaleCheck(context.Context, string)
	RowsRead(context.Context, int64)
	PositionRequest(context.Context, string)
	PushDuration(context.Context, time.Duration, string)
}
