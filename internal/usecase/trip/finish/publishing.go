package finish

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

type publisher interface {
	TripCompleted(context.Context, domaintrip.Trip) error
}

type PublishingUseCase struct {
	finish    *UseCase
	publisher publisher
}

func NewPublishing(finish *UseCase, publisher publisher) *PublishingUseCase {
	return &PublishingUseCase{finish: finish, publisher: publisher}
}

func (uc *PublishingUseCase) Execute(ctx context.Context, id uuid.UUID) (domaintrip.Trip, error) {
	trip, err := uc.finish.Execute(ctx, id)
	if err != nil {
		return trip, err
	}
	if err := uc.publisher.TripCompleted(ctx, trip); err != nil {
		uc.finish.logger.LogAttrs(ctx, slog.LevelError, "publish trip completed failed", slog.String("trip_id", id.String()), slog.Any("error", err))
	}
	return trip, nil
}
