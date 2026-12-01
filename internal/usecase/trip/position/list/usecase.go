package list

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

type UseCase struct{ repository tripRepository }

func New(repository tripRepository) *UseCase { return &UseCase{repository: repository} }
func (uc *UseCase) Execute(ctx context.Context, id uuid.UUID) ([]domaintrip.Position, error) {
	if _, err := uc.repository.Get(ctx, id); err != nil {
		return nil, fmt.Errorf("get trip for route: %w", err)
	}
	points, err := uc.repository.ListPositions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get trip positions: %w", err)
	}
	if points == nil {
		points = make([]domaintrip.Position, 0)
	}
	return points, nil
}
