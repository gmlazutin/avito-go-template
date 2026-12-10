package addposition

import (
	"context"
	"time"

	"github.com/google/uuid"

	domain "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/generated/trip/v1"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/wire"
)

type useCase interface {
	Execute(context.Context, uuid.UUID, domain.Coordinates, time.Time) (domain.Position, error)
}

type PositionAdder struct{ useCase useCase }

func New(useCase useCase) PositionAdder { return PositionAdder{useCase: useCase} }

func (h PositionAdder) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	id, err := wire.ID("trip_id", req.GetTripId())
	if err != nil {
		return nil, err
	}
	coordinates, err := wire.Coordinates("coordinates", req.GetCoordinates())
	if err != nil {
		return nil, err
	}
	at, err := wire.Timestamp("recorded_at", req.GetRecordedAt())
	if err != nil {
		return nil, err
	}
	position, err := h.useCase.Execute(ctx, id, coordinates, at)
	if err != nil {
		return nil, err
	}
	return wire.Position(position), nil
}
