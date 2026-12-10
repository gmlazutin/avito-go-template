package create

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/generated/trip/v1"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/wire"
)

type useCase interface {
	Execute(context.Context, domain.NewTrip, *uuid.UUID) (domain.Trip, bool, error)
}

type Creator struct{ useCase useCase }

func New(useCase useCase) Creator { return Creator{useCase: useCase} }

func (h Creator) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	input, err := wire.NewTrip(req)
	if err != nil {
		return nil, err
	}
	trip, _, err := h.useCase.Execute(ctx, input, nil)
	if err != nil {
		return nil, err
	}
	return wire.Trip(trip), nil
}
