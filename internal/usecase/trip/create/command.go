package create

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

type commandInbox interface {
	ClaimCommand(context.Context, uuid.UUID, uuid.UUID) (bool, error)
}

type CommandUseCase struct {
	create *UseCase
	inbox  commandInbox
}

func NewCommand(create *UseCase, inbox commandInbox) *CommandUseCase {
	return &CommandUseCase{create: create, inbox: inbox}
}

func (uc *CommandUseCase) Execute(ctx context.Context, commandID uuid.UUID, input domaintrip.NewTrip) (bool, error) {
	trip, err := domaintrip.New(uc.create.idGenerator.New(), input, uc.create.clock.Now().UTC())
	if err != nil {
		return false, err
	}

	var created bool
	err = uc.create.txManager.Do(ctx, func(txCtx context.Context) error {
		claimed, err := uc.inbox.ClaimCommand(txCtx, commandID, trip.State().ID)
		if err != nil || !claimed {
			return err
		}
		trip, err = uc.create.saveTrip(txCtx, trip)
		if err == nil {
			created = true
		}
		return err
	})
	if err != nil {
		return false, fmt.Errorf("create trip from command: %w", err)
	}
	if created {
		uc.create.recordCreated(ctx, trip)
	}
	return created, nil
}
