//go:build integration

package trip_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/infra/postgres/transaction"
	"github.com/gmlazutin/avito-go-template/internal/infra/telemetry"
	"github.com/gmlazutin/avito-go-template/internal/model"
	triprepository "github.com/gmlazutin/avito-go-template/internal/repository/trip"
	positioncreate "github.com/gmlazutin/avito-go-template/internal/usecase/trip/position/create"
	"github.com/gmlazutin/avito-go-template/internal/worker/positions"
)

func TestPositionStorageAndRollback(t *testing.T) {
	t.Parallel()
	pool, repo, tx := newPositionsRepository(t)
	useCase := newPositionUseCase(t, repo, tx)
	value := newTrip(t, uuid.New())
	if _, err := repo.Create(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	id := value.State().ID
	now := time.Now().UTC().Truncate(time.Microsecond)
	times := []time.Time{now, now.Add(-time.Hour), now}
	saved := make([]domaintrip.Position, 0, len(times))
	for _, at := range times {
		point, err := domaintrip.NewPosition(id, domaintrip.Coordinates{}, at, now)
		if err != nil {
			t.Fatal(err)
		}
		result, err := useCase.Execute(context.Background(), id, point.Coordinates, at)
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, result)
	}
	stored, err := repo.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if at := stored.State().LastPositionAt; at == nil || !at.Equal(now) {
		t.Fatalf("last position moved backwards: %v", at)
	}
	points, err := repo.ListPositions(context.Background(), id, domaintrip.PositionFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 3 || points[0].ID != saved[1].ID || points[1].ID != saved[0].ID || points[2].ID != saved[2].ID {
		t.Fatalf("unexpected route order: %+v", points)
	}
	checkFilteredRoute(t, repo, id, now, saved)
	if _, err := pool.Exec(context.Background(), "ALTER TABLE trips ADD CONSTRAINT position_update_failure CHECK (last_position_at IS NULL) NOT VALID"); err != nil {
		t.Fatal(err)
	}
	_, err = useCase.Execute(context.Background(), id, domaintrip.Coordinates{}, now.Add(time.Minute))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("unexpected transaction error: %v", err)
	}
	points, err = repo.ListPositions(context.Background(), id, domaintrip.PositionFilter{})
	if err != nil || len(points) != 3 {
		t.Fatalf("point insert not rolled back: %v, %v", points, err)
	}
	stored, err = repo.Get(context.Background(), id)
	if err != nil || stored.State().LastPositionAt == nil || !stored.State().LastPositionAt.Equal(now) {
		t.Fatalf("timestamp not rolled back: %v", err)
	}
	empty, err := repo.ListPositions(context.Background(), uuid.New(), domaintrip.PositionFilter{})
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected empty slice: %v, %v", empty, err)
	}
	if _, err := repo.UpdateLastPositionAt(context.Background(), uuid.New(), now); !errors.Is(err, domaintrip.ErrTripNotFound) {
		t.Fatalf("expected missing trip: %v", err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func checkFilteredRoute(t *testing.T, repo *triprepository.Repository, id uuid.UUID, now time.Time, saved []domaintrip.Position) {
	t.Helper()
	from := now.Add(-time.Hour + time.Nanosecond)
	filtered, err := repo.ListPositions(t.Context(), id, domaintrip.PositionFilter{From: &from, To: &now, Limit: 1})
	if err != nil || len(filtered) != 1 || filtered[0].ID != saved[0].ID {
		t.Fatalf("unexpected filtered route: %+v, %v", filtered, err)
	}
	to := now.Add(-time.Nanosecond)
	filtered, err = repo.ListPositions(t.Context(), id, domaintrip.PositionFilter{To: &to})
	if err != nil || len(filtered) != 1 || filtered[0].ID != saved[1].ID {
		t.Fatalf("unexpected upper bound result: %+v, %v", filtered, err)
	}
}

func TestScanStaleBatchesAndSnapshot(t *testing.T) {
	t.Parallel()
	pool, repo, _ := newPositionsRepository(t)
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	seedPollingTrips(t, pool, 250, now.Add(-time.Hour))
	var seen []model.StaleTrip
	var sizes []int
	var callbackErr error
	err := repo.ScanStale(context.Background(), now, time.Minute, 100, func(batch []model.StaleTrip) bool {
		sizes = append(sizes, len(batch))
		seen = append(seen, batch...)
		if len(sizes) == 1 {
			_, callbackErr = pool.Exec(context.Background(), "UPDATE trips SET last_position_at=$1 WHERE id=$2", now.Add(-2*time.Minute), batch[0].TripID)
		}
		return callbackErr == nil
	})
	if err != nil || callbackErr != nil {
		t.Fatalf("scan error: %v, callback: %v", err, callbackErr)
	}
	if len(seen) != 250 || len(sizes) != 3 || sizes[0] != 100 || sizes[1] != 100 || sizes[2] != 50 {
		t.Fatalf("unexpected pages: %v, total=%d", sizes, len(seen))
	}
	ids := make(map[uuid.UUID]bool)
	for i, item := range seen {
		if ids[item.TripID] {
			t.Fatalf("duplicate trip %s", item.TripID)
		}
		ids[item.TripID] = true
		if !item.StaleSince.Equal(now.Add(-time.Hour)) {
			t.Fatalf("snapshot changed: %+v", item)
		}
		if i > 0 && strings.Compare(seen[i-1].TripID.String(), item.TripID.String()) >= 0 {
			t.Fatal("unstable tie order")
		}
	}
	calls := 0
	if err := repo.ScanStale(context.Background(), now, time.Minute, 100, func([]model.StaleTrip) bool { calls++; return false }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("continued after callback refused: %d", calls)
	}
}

func TestScanStaleFilteringAndCancellation(t *testing.T) {
	t.Parallel()
	pool, repo, _ := newPositionsRepository(t)
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	ids := seedPollingTrips(t, pool, 5, now.Add(-time.Hour))
	commands := []struct {
		sql  string
		args []any
	}{
		{"UPDATE trips SET last_position_at=$1 WHERE id=$2", []any{now, ids[1]}},
		{"UPDATE trips SET status='completed', finished_at=$1 WHERE id=$2", []any{now, ids[2]}},
		{"UPDATE trips SET started_at=$1 WHERE id=$2", []any{now.Add(-time.Minute), ids[3]}},
		{"UPDATE trips SET last_position_at=$1 WHERE id=$2", []any{now.Add(-2 * time.Minute), ids[4]}},
	}
	for _, cmd := range commands {
		if _, err := pool.Exec(context.Background(), cmd.sql, cmd.args...); err != nil {
			t.Fatal(err)
		}
	}
	var seen []model.StaleTrip
	if err := repo.ScanStale(context.Background(), now, time.Minute, 1, func(batch []model.StaleTrip) bool { seen = append(seen, batch...); return true }); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0].TripID != ids[0] || seen[1].TripID != ids[4] {
		t.Fatalf("unexpected stale trips: %+v", seen)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := repo.ScanStale(ctx, now, time.Minute, 1, func([]model.StaleTrip) bool { cancel(); return true })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation: %v", err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := repo.ScanStale(context.Background(), now, time.Minute, 0, func([]model.StaleTrip) bool { return true }); err == nil {
		t.Fatal("accepted zero batch size")
	}
}

func newPositionsRepository(t *testing.T) (*pgxpool.Pool, *triprepository.Repository, *transaction.Manager) {
	t.Helper()
	admin, _, _ := newRepository(t)
	schema := "positions_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Errorf("clean test schema: %v", err)
		}
	})
	if _, err := admin.Exec(ctx, "CREATE TABLE "+quoted+".trips (LIKE trips INCLUDING ALL); CREATE TABLE "+quoted+".trip_positions (LIKE trip_positions INCLUDING ALL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx,
		"CREATE SEQUENCE "+quoted+".trip_positions_id_seq; "+
			"ALTER TABLE "+quoted+".trip_positions ALTER COLUMN id SET DEFAULT nextval('"+quoted+".trip_positions_id_seq'::regclass); "+
			"ALTER SEQUENCE "+quoted+".trip_positions_id_seq OWNED BY "+quoted+".trip_positions.id; "+
			"ALTER TABLE "+quoted+".trip_positions ADD FOREIGN KEY (trip_id) REFERENCES "+quoted+".trips(id) ON DELETE CASCADE"); err != nil {
		t.Fatal(err)
	}
	cfg := admin.Config().Copy()
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, triprepository.NewRepository(pool, integrationTimeout), transaction.NewManager(pool, integrationTimeout)
}

func newPositionUseCase(t *testing.T, repository *triprepository.Repository, tx *transaction.Manager) *positioncreate.UseCase {
	t.Helper()
	metrics, err := telemetry.NewPositionMetrics(metricnoop.NewMeterProvider())
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	worker, err := positions.New(positions.Config{
		CheckInterval:  30 * time.Second,
		StaleAfter:     time.Minute,
		RequestTimeout: time.Second,
		Workers:        1,
		QueueSize:      10,
		ScanBatchSize:  100,
	}, repository, nil, positions.RealClock{}, logger, metrics, tracenoop.NewTracerProvider().Tracer("test"))
	if err != nil {
		t.Fatal(err)
	}
	return positioncreate.New(repository, tx, positions.RealClock{}, worker, metrics)
}

func seedPollingTrips(t *testing.T, pool *pgxpool.Pool, n int, startedAt time.Time) []uuid.UUID {
	t.Helper()
	ids := make([]uuid.UUID, n)
	rows := make([][]any, n)
	for i := range n {
		ids[i] = uuid.New()
		rows[i] = []any{ids[i], uuid.New(), uuid.New(), 0.0, 0.0, 0.0, 0.0, int64(100), "active", startedAt}
	}
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()
	_, err := pool.CopyFrom(ctx, pgx.Identifier{"trips"}, []string{"id", "user_id", "driver_id", "start_latitude", "start_longitude", "end_latitude", "end_longitude", "price", "status", "started_at"}, pgx.CopyFromRows(rows))
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

type staleQueryRecorder struct {
	queries []struct {
		sql  string
		args []any
	}
}

func TestPositionForeignKeyAndSequence(t *testing.T) {
	t.Parallel()
	pool, repo, _ := newPositionsRepository(t)
	_, err := repo.CreatePosition(context.Background(), domaintrip.Position{
		TripID: uuid.New(), RecordedAt: time.Now().UTC(),
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Fatalf("expected foreign key violation, got %v", err)
	}
	var isolated bool
	if err := pool.QueryRow(context.Background(),
		"SELECT pg_get_serial_sequence('trip_positions', 'id') = current_schema() || '.trip_positions_id_seq'").Scan(&isolated); err != nil {
		t.Fatal(err)
	}
	if !isolated {
		t.Fatal("position IDs must use the test schema's sequence")
	}
}

func (r *staleQueryRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "SELECT id, driver_id, COALESCE") {
		r.queries = append(r.queries, struct {
			sql  string
			args []any
		}{data.SQL, append([]any(nil), data.Args...)})
	}
	return ctx
}

func (*staleQueryRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestStaleIndexPlans(t *testing.T) {
	t.Parallel()
	pool, _, _ := newPositionsRepository(t)
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	seedPollingTrips(t, pool, 5000, now.Add(-time.Hour))
	if _, err := pool.Exec(context.Background(), "ANALYZE trips"); err != nil {
		t.Fatal(err)
	}
	recorder := &staleQueryRecorder{}
	cfg := pool.Config().Copy()
	cfg.ConnConfig.Tracer = recorder
	tracedPool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer tracedPool.Close()
	repo := triprepository.NewRepository(tracedPool, integrationTimeout)
	pages := 0
	if err := repo.ScanStale(context.Background(), now, time.Minute, 100, func([]model.StaleTrip) bool {
		pages++
		return pages < 2
	}); err != nil {
		t.Fatal(err)
	}
	if len(recorder.queries) != 2 {
		t.Fatalf("expected two captured page queries, got %d", len(recorder.queries))
	}
	for _, query := range recorder.queries {
		if !strings.Contains(query.sql, "status = 'active'") {
			t.Fatal("partial-index predicate must remain constant in generic plans")
		}
		rows, err := pool.Query(context.Background(), "EXPLAIN (ANALYZE, BUFFERS) "+query.sql, query.args...)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			lines = append(lines, line)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		plan := strings.Join(lines, "\n")
		t.Log(plan)
		if !strings.Contains(plan, "Index Scan") && !strings.Contains(plan, "Index Only Scan") {
			t.Fatalf("expected index access: %s", plan)
		}
	}
}
