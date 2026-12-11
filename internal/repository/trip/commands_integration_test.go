//go:build integration

package trip_test

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"golang.org/x/sync/errgroup"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/infra/telemetry"
	tripcreate "github.com/gmlazutin/avito-go-template/internal/usecase/trip/create"
)

func TestConcurrentCommandClaim(t *testing.T) {
	t.Parallel()
	pool, repo, tx := newRepository(t)
	metrics, err := telemetry.NewTripMetrics(metricnoop.NewMeterProvider(), 0)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	create := tripcreate.New(repo, tx, httpTestClock{}, httpTestIDs{}, logger, metrics)
	command := tripcreate.NewCommand(create, repo)
	id, user := uuid.New(), uuid.New()
	drivers := [2]uuid.UUID{uuid.New(), uuid.New()}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM trips WHERE driver_id IN ($1,$2)", drivers[0], drivers[1]); err != nil {
			t.Errorf("clean command trips: %v", err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()

	var created [2]bool
	group, ctx := errgroup.WithContext(ctx)
	for i, driver := range drivers {
		group.Go(func() error {
			var err error
			created[i], err = command.Execute(ctx, id, domaintrip.NewTrip{UserID: user, DriverID: driver, Price: 100})
			return err
		})
	}
	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}
	if created[0] == created[1] {
		t.Fatalf("expected one winner, got %v", created)
	}
	var count int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM trips WHERE driver_id IN ($1,$2)", drivers[0], drivers[1]).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected one trip, got %d", count)
	}
}
