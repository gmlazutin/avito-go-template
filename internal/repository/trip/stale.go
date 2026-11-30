package trip

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	"github.com/gmlazutin/avito-go-template/internal/infra/postgres"
	"github.com/gmlazutin/avito-go-template/internal/model"
)

const staleSinceExpression = "COALESCE(last_position_at, started_at)"

// ScanStale reads bounded pages from one snapshot. The callback must return
// false to stop early. It runs after the page's rows have been closed.
func (r *Repository) ScanStale(ctx context.Context, now time.Time, staleAfter time.Duration, batchSize int, consumeBatch func([]model.StaleTrip) bool) (resultErr error) {
	if staleAfter <= 0 || batchSize <= 0 || consumeBatch == nil {
		return fmt.Errorf("scan stale trips: positive threshold, positive batch size and callback are required")
	}
	scanCtx, cancel := context.WithTimeout(postgres.WithCollection(ctx, "trips"), r.queryTimeout)
	defer cancel()
	tx, err := r.pool.BeginTx(scanCtx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("begin stale trips snapshot: %w", err)
	}
	defer func() {
		rollbackCtx, rollbackCancel := context.WithTimeout(context.WithoutCancel(ctx), r.queryTimeout)
		defer rollbackCancel()
		if err := tx.Rollback(rollbackCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			resultErr = errors.Join(resultErr, fmt.Errorf("rollback stale trips snapshot: %w", err))
		}
	}()
	var cursor *model.StaleTrip
	for {
		batch, err := readStaleBatch(scanCtx, tx, now, staleAfter, batchSize, cursor)
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		last := batch[len(batch)-1]
		if !consumeBatch(batch) || len(batch) < batchSize {
			break
		}
		cursor = &last
	}
	if err := tx.Commit(scanCtx); err != nil {
		return fmt.Errorf("commit stale trips snapshot: %w", err)
	}
	return nil
}

func readStaleBatch(ctx context.Context, tx pgx.Tx, now time.Time, staleAfter time.Duration, batchSize int, cursor *model.StaleTrip) ([]model.StaleTrip, error) {
	if batchSize <= 0 {
		return nil, fmt.Errorf("read stale trips page: batch size must be positive")
	}
	builder := sqlBuilder.Select("id", "driver_id", staleSinceExpression).
		From("trips").
		Where("status = 'active'").
		Where(squirrel.Expr(staleSinceExpression+" < ?::timestamptz - ?::double precision * INTERVAL '1 second'", now, staleAfter.Seconds())).
		OrderBy(staleSinceExpression, "id").
		Limit(uint64(batchSize))
	if cursor != nil {
		builder = builder.Where(squirrel.Expr("("+staleSinceExpression+", id) > (?::timestamptz, ?::uuid)", cursor.StaleSince, cursor.TripID))
	}
	query, args, err := builder.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build stale trips page: %w", err)
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query stale trips page: %w", err)
	}
	defer rows.Close()
	batch := make([]model.StaleTrip, 0, batchSize)
	for rows.Next() {
		var item model.StaleTrip
		if err := rows.Scan(&item.TripID, &item.DriverID, &item.StaleSince); err != nil {
			return nil, fmt.Errorf("scan stale trip: %w", err)
		}
		batch = append(batch, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read stale trips page: %w", err)
	}
	return batch, nil
}
