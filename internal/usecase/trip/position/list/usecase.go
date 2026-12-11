package list

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

type UseCase struct{ repository tripRepository }

func New(repository tripRepository) *UseCase { return &UseCase{repository: repository} }
func (uc *UseCase) Execute(ctx context.Context, id uuid.UUID, filter domaintrip.PositionFilter) ([]domaintrip.Position, error) {
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		return nil, &domaintrip.ValidationError{Field: "to", Reason: "must be at or after from"}
	}
	if _, err := uc.repository.Get(ctx, id); err != nil {
		return nil, fmt.Errorf("get trip for route: %w", err)
	}
	points, err := uc.repository.ListPositions(ctx, id, filter)
	if err != nil {
		return nil, fmt.Errorf("get trip positions: %w", err)
	}
	if points == nil {
		points = make([]domaintrip.Position, 0)
	}
	return points, nil
}
