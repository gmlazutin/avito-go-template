package listpositions

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/generated/trip/v1"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/wire"
)

type useCase interface {
	Execute(context.Context, uuid.UUID, domain.PositionFilter) ([]domain.Position, error)
}

type PositionLister struct{ useCase useCase }

func New(useCase useCase) PositionLister { return PositionLister{useCase: useCase} }

func (h PositionLister) ListPositions(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	id, err := wire.ID("trip_id", req.GetTripId())
	if err != nil {
		return nil, err
	}
	filter, err := wire.PositionFilter(req)
	if err != nil {
		return nil, err
	}
	positions, err := h.useCase.Execute(ctx, id, filter)
	if err != nil {
		return nil, err
	}
	result := make([]*tripv1.Position, 0, len(positions))
	for _, position := range positions {
		result = append(result, wire.Position(position))
	}
	return &tripv1.ListPositionsResponse{Positions: result}, nil
}
