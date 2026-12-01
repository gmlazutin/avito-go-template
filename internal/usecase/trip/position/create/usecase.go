package create

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

type UseCase struct {
	repository tripRepository
	txManager  txManager
	clock      clock
	pending    pendingRequests
	metrics    positionMetrics
}

func New(repository tripRepository, txManager txManager, clock clock, pending pendingRequests, metrics positionMetrics) *UseCase {
	return &UseCase{repository: repository, txManager: txManager, clock: clock, pending: pending, metrics: metrics}
}

func (uc *UseCase) Execute(ctx context.Context, id uuid.UUID, coordinates domaintrip.Coordinates, recordedAt time.Time) (domaintrip.Position, error) {
	point, err := domaintrip.NewPosition(id, coordinates, recordedAt, uc.clock.Now())
	if err != nil {
		return domaintrip.Position{}, fmt.Errorf("validate position: %w", err)
	}
	var saved domaintrip.Position
	err = uc.txManager.Do(ctx, func(txCtx context.Context) error {
		trip, err := uc.repository.GetForUpdate(txCtx, id)
		if err != nil {
			return fmt.Errorf("lock trip for position: %w", err)
		}
		if err := trip.CheckPositionAllowed(); err != nil {
			return err
		}
		saved, err = uc.repository.CreatePosition(txCtx, point)
		if err != nil {
			return fmt.Errorf("save position: %w", err)
		}
		if _, err := uc.repository.UpdateLastPositionAt(txCtx, id, point.RecordedAt); err != nil {
			return fmt.Errorf("save last position time: %w", err)
		}
		return nil
	})
	if err != nil {
		return domaintrip.Position{}, fmt.Errorf("create position: %w", err)
	}
	uc.pending.Cancel(ctx, id)
	uc.metrics.PositionSaved(ctx)
	return saved, nil
}
