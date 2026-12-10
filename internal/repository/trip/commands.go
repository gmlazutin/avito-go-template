package trip

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/gmlazutin/avito-go-template/internal/infra/postgres"
	"github.com/gmlazutin/avito-go-template/internal/infra/postgres/transaction"
)

func (r *Repository) ClaimCommand(ctx context.Context, commandID, tripID uuid.UUID) (bool, error) {
	query, args, err := sqlBuilder.Insert("processed_commands").
		Columns("command_id", "trip_id").
		Values(commandID, tripID).
		Suffix("ON CONFLICT (command_id) DO NOTHING").
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build command claim: %w", err)
	}
	queryCtx, cancel := context.WithTimeout(postgres.WithCollection(ctx, "processed_commands"), r.queryTimeout)
	defer cancel()

	tag, err := transaction.Executor(ctx, r.pool).Exec(queryCtx, query, args...)
	if err != nil {
		return false, fmt.Errorf("claim command: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
