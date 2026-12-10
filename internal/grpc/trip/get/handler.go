package get

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/generated/trip/v1"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/wire"
)

type useCase interface {
	Execute(context.Context, uuid.UUID) (domain.Trip, error)
}

type Getter struct{ useCase useCase }

func New(useCase useCase) Getter { return Getter{useCase: useCase} }

func (h Getter) GetTrip(ctx context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	id, err := wire.ID("trip_id", req.GetTripId())
	if err != nil {
		return nil, err
	}
	trip, err := h.useCase.Execute(ctx, id)
	if err != nil {
		return nil, err
	}
	return wire.Trip(trip), nil
}
