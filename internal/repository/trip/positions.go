package trip

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/infra/postgres"
	"github.com/gmlazutin/avito-go-template/internal/infra/postgres/transaction"
)

func (r *Repository) CreatePosition(ctx context.Context, point domaintrip.Position) (domaintrip.Position, error) {
	query, args, err := sqlBuilder.Insert("trip_positions").
		Columns("trip_id", "latitude", "longitude", "recorded_at").
		Values(point.TripID, point.Coordinates.Latitude, point.Coordinates.Longitude, point.RecordedAt).
		Suffix("RETURNING id, trip_id, latitude, longitude, recorded_at").
		ToSql()
	if err != nil {
		return domaintrip.Position{}, fmt.Errorf("build insert trip position: %w", err)
	}
	queryCtx, cancel := context.WithTimeout(postgres.WithCollection(ctx, "trip_positions"), r.queryTimeout)
	defer cancel()
	var saved domaintrip.Position
	err = transaction.Executor(ctx, r.pool).QueryRow(queryCtx, query, args...).
		Scan(&saved.ID, &saved.TripID, &saved.Coordinates.Latitude, &saved.Coordinates.Longitude, &saved.RecordedAt)
	if err != nil {
		return domaintrip.Position{}, fmt.Errorf("insert trip position: %w", err)
	}
	return saved, nil
}

func (r *Repository) UpdateLastPositionAt(ctx context.Context, tripID uuid.UUID, recordedAt time.Time) (domaintrip.Trip, error) {
	query, args, err := sqlBuilder.Update("trips").
		Set("last_position_at", squirrel.Expr("GREATEST(COALESCE(last_position_at, ?::timestamptz), ?::timestamptz)", recordedAt, recordedAt)).
		Set("updated_at", squirrel.Expr("now()")).
		Where(squirrel.Eq{"id": tripID}).
		Suffix("RETURNING " + tripColumns).
		ToSql()
	if err != nil {
		return domaintrip.Trip{}, fmt.Errorf("build update last position time: %w", err)
	}
	value, err := r.queryTrip(ctx, query, args...)
	if errors.Is(err, pgx.ErrNoRows) {
		return domaintrip.Trip{}, domaintrip.ErrTripNotFound
	}
	if err != nil {
		return domaintrip.Trip{}, fmt.Errorf("update last position time: %w", err)
	}
	return value, nil
}

func (r *Repository) ListPositions(ctx context.Context, tripID uuid.UUID, filter domaintrip.PositionFilter) ([]domaintrip.Position, error) {
	builder := sqlBuilder.Select("id", "trip_id", "latitude", "longitude", "recorded_at").
		From("trip_positions").
		Where(squirrel.Eq{"trip_id": tripID}).
		OrderBy("recorded_at", "id")
	if filter.From != nil {
		from := filter.From.Truncate(time.Microsecond)
		if from.Before(*filter.From) {
			from = from.Add(time.Microsecond)
		}
		builder = builder.Where(squirrel.GtOrEq{"recorded_at": from})
	}
	if filter.To != nil {
		builder = builder.Where(squirrel.LtOrEq{"recorded_at": filter.To.Truncate(time.Microsecond)})
	}
	if filter.Limit > 0 {
		builder = builder.Limit(filter.Limit)
	}
	query, args, err := builder.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build list trip positions: %w", err)
	}
	queryCtx, cancel := context.WithTimeout(postgres.WithCollection(ctx, "trip_positions"), r.queryTimeout)
	defer cancel()
	rows, err := transaction.Executor(ctx, r.pool).Query(queryCtx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query trip positions: %w", err)
	}
	defer rows.Close()
	points := make([]domaintrip.Position, 0)
	for rows.Next() {
		var point domaintrip.Position
		if err := rows.Scan(&point.ID, &point.TripID, &point.Coordinates.Latitude, &point.Coordinates.Longitude, &point.RecordedAt); err != nil {
			return nil, fmt.Errorf("scan trip position: %w", err)
		}
		points = append(points, point)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read trip positions: %w", err)
	}
	return points, nil
}
