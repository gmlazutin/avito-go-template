package positions

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/mock/gomock"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/model"
)

type fixture struct {
	worker  *Worker
	repo    *MocktripRepository
	gateway *MockPushGateway
	metrics *Mockmetrics
	clock   *Mockclock
	now     time.Time
	spans   *tracetest.SpanRecorder
}

func newFixture(t *testing.T, capacity, workers int) *fixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	repo, gateway, metrics, clock, logger := NewMocktripRepository(ctrl), NewMockPushGateway(ctrl), NewMockmetrics(ctrl), NewMockclock(ctrl), NewMocklogger(ctrl)
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	clock.EXPECT().Now().Return(now).AnyTimes()
	logger.EXPECT().LogAttrs(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	worker, err := New(Config{CheckInterval: 30 * time.Second, StaleAfter: time.Minute, RequestTimeout: time.Second, Workers: workers, QueueSize: capacity, ScanBatchSize: 100}, repo, gateway, clock, logger, metrics, provider.Tracer("test"))
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{worker: worker, repo: repo, gateway: gateway, metrics: metrics, clock: clock, now: now, spans: spans}
}

func (f *fixture) trip(t *testing.T, id uuid.UUID) domaintrip.Trip {
	t.Helper()
	trip, err := domaintrip.New(id, domaintrip.NewTrip{UserID: uuid.New(), DriverID: uuid.New()}, f.now.Add(-2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return trip
}

func stale(trip domaintrip.Trip) model.StaleTrip {
	state := trip.State()
	return model.StaleTrip{TripID: state.ID, DriverID: state.DriverID, StaleSince: state.StartedAt}
}

func (f *fixture) start(t *testing.T, ctx context.Context) chan time.Time {
	t.Helper()
	ticks := make(chan time.Time, 1)
	ticker := NewMockTicker(gomock.NewController(t))
	ticker.EXPECT().C().Return(ticks).AnyTimes()
	ticker.EXPECT().Stop()
	f.clock.EXPECT().NewTicker(f.worker.cfg.CheckInterval).Return(ticker)
	f.worker.Start(ctx)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := f.worker.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return ticks
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatal("timed out waiting for background work")
		var zero T
		return zero
	}
}

func TestScanBatchesAndOverflow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                          string
		capacity, pages, queued, rows int
	}{
		{"all pages", 300, 3, 250, 250}, {"stop at first drop", 50, 1, 50, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, tc.capacity, 1)
			trips := make([]model.StaleTrip, 250)
			for i := range trips {
				trips[i] = stale(f.trip(t, uuid.New()))
				trips[i].StaleSince = f.now.Add(-time.Hour).Add(time.Duration(i))
			}
			calls := 0
			f.repo.EXPECT().ScanStale(gomock.Any(), f.now, time.Minute, 100, gomock.Any()).DoAndReturn(func(_ context.Context, _ time.Time, _ time.Duration, _ int, consume func([]model.StaleTrip) bool) error {
				for start := 0; start < len(trips); start += 100 {
					calls++
					end := min(start+100, len(trips))
					if !consume(trips[start:end]) {
						break
					}
				}
				return nil
			})
			f.metrics.EXPECT().StaleCheck(gomock.Any(), string(Queued)).Times(tc.queued)
			if tc.capacity < 250 {
				f.metrics.EXPECT().StaleCheck(gomock.Any(), string(Dropped))
			}
			f.metrics.EXPECT().RowsRead(gomock.Any(), int64(tc.rows))
			f.worker.check(context.Background())
			if calls != tc.pages || f.worker.QueueSize() != tc.queued {
				t.Fatalf("pages=%d queued=%d", calls, f.worker.QueueSize())
			}
		})
	}
}

func TestDuplicateAndCancellation(t *testing.T) {
	t.Parallel()
	f := newFixture(t, 1, 1)
	trip := stale(f.trip(t, uuid.New()))
	f.repo.EXPECT().ScanStale(gomock.Any(), f.now, time.Minute, 100, gomock.Any()).DoAndReturn(func(_ context.Context, _ time.Time, _ time.Duration, _ int, consume func([]model.StaleTrip) bool) error {
		consume([]model.StaleTrip{trip})
		return nil
	}).Times(2)
	f.metrics.EXPECT().StaleCheck(gomock.Any(), string(Queued))
	f.metrics.EXPECT().StaleCheck(gomock.Any(), string(Duplicate))
	f.metrics.EXPECT().RowsRead(gomock.Any(), int64(1)).Times(2)
	f.metrics.EXPECT().PositionRequest(gomock.Any(), resultCancelled)
	f.worker.check(context.Background())
	f.worker.check(context.Background())
	f.worker.Cancel(context.Background(), trip.TripID)
	f.worker.Cancel(context.Background(), trip.TripID)
	if f.worker.QueueSize() != 0 {
		t.Fatal("cancelled task remained in queue")
	}
	f.start(t, context.Background())
}

func TestScannerAccountsForEviction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, 1, 1)
	fresh, old := stale(f.trip(t, uuid.New())), stale(f.trip(t, uuid.New()))
	old.StaleSince = old.StaleSince.Add(-time.Hour)
	f.worker.queue.Enqueue(Task{Trip: fresh})
	f.repo.EXPECT().ScanStale(gomock.Any(), f.now, time.Minute, 100, gomock.Any()).DoAndReturn(func(_ context.Context, _ time.Time, _ time.Duration, _ int, consume func([]model.StaleTrip) bool) error {
		if consume([]model.StaleTrip{old}) {
			t.Error("scanner must stop after eviction")
		}
		return nil
	})
	f.metrics.EXPECT().StaleCheck(gomock.Any(), string(Queued))
	f.metrics.EXPECT().StaleCheck(gomock.Any(), string(Dropped))
	f.metrics.EXPECT().RowsRead(gomock.Any(), int64(1))
	f.worker.check(context.Background())
	task, _ := f.worker.queue.Next()
	if task.Trip.TripID != old.TripID {
		t.Fatal("older task was not admitted")
	}
}

func TestFixedWorkerPoolDrainsQueue(t *testing.T) {
	t.Parallel()
	f := newFixture(t, 8, 2)
	for range 8 {
		f.worker.queue.Enqueue(Task{Trip: stale(f.trip(t, uuid.New()))})
	}
	f.repo.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id uuid.UUID) (domaintrip.Trip, error) { return f.trip(t, id), nil }).Times(8)
	entered, release := make(chan struct{}, 8), make(chan struct{})
	var calls, active, maximum atomic.Int64
	f.gateway.EXPECT().RequestPosition(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > f.worker.cfg.RequestTimeout {
			t.Error("task timeout not set")
		}
		current := active.Add(1)
		for observed := maximum.Load(); current > observed; observed = maximum.Load() {
			if maximum.CompareAndSwap(observed, current) {
				break
			}
		}
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		active.Add(-1)
		return nil
	}).Times(8)
	f.metrics.EXPECT().PositionRequest(gomock.Any(), resultSuccess).Times(8)
	f.metrics.EXPECT().PushDuration(gomock.Any(), time.Duration(0), resultSuccess).Times(8)
	f.start(t, context.Background())
	receive(t, entered)
	receive(t, entered)
	if f.worker.ActiveWorkers() != 2 || f.worker.QueueSize() != 6 {
		t.Errorf("active=%d pending=%d", f.worker.ActiveWorkers(), f.worker.QueueSize())
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.worker.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 8 || maximum.Load() != 2 || f.worker.ActiveWorkers() != 0 || f.worker.QueueSize() != 0 {
		t.Fatalf("calls=%d maximum=%d", calls.Load(), maximum.Load())
	}
}

func TestPushFailureDoesNotStopWorkerAndTraceLinks(t *testing.T) {
	t.Parallel()
	f := newFixture(t, 2, 1)
	trips := []model.StaleTrip{stale(f.trip(t, uuid.New())), stale(f.trip(t, uuid.New()))}
	f.repo.EXPECT().ScanStale(gomock.Any(), f.now, time.Minute, 100, gomock.Any()).DoAndReturn(func(_ context.Context, _ time.Time, _ time.Duration, _ int, consume func([]model.StaleTrip) bool) error {
		consume(trips)
		return nil
	})
	f.metrics.EXPECT().StaleCheck(gomock.Any(), string(Queued)).Times(2)
	f.metrics.EXPECT().RowsRead(gomock.Any(), int64(2))
	f.worker.check(context.Background())
	f.repo.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id uuid.UUID) (domaintrip.Trip, error) { return f.trip(t, id), nil }).Times(2)
	gomock.InOrder(
		f.gateway.EXPECT().RequestPosition(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("push unavailable")),
		f.gateway.EXPECT().RequestPosition(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil),
	)
	for _, result := range []string{resultError, resultSuccess} {
		f.metrics.EXPECT().PositionRequest(gomock.Any(), result)
		f.metrics.EXPECT().PushDuration(gomock.Any(), time.Duration(0), result)
	}
	f.start(t, context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.worker.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	spans := f.spans.Ended()
	if len(spans) != 3 {
		t.Fatalf("expected scan and two task spans, got %d", len(spans))
	}
	scan := spans[0].SpanContext()
	for _, span := range spans[1:] {
		if span.Parent().IsValid() || span.SpanContext().TraceID() == scan.TraceID() || len(span.Links()) != 1 || !span.Links()[0].SpanContext.Equal(scan) {
			t.Fatalf("invalid async span link: %v", span.Links())
		}
	}
}

func TestWorkerRechecksTrip(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"fresh", "completed", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, 1, 1)
			trip := f.trip(t, uuid.New())
			task := Task{Trip: stale(trip)}
			var err error
			switch scenario {
			case "fresh":
				state := trip.State()
				state.LastPositionAt = &f.now
				trip, err = domaintrip.Restore(state)
			case "completed":
				err = trip.Finish(f.now)
			}
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "missing" {
				err = domaintrip.ErrTripNotFound
			}
			f.repo.EXPECT().Get(gomock.Any(), task.Trip.TripID).Return(trip, err)
			f.metrics.EXPECT().PositionRequest(gomock.Any(), resultCancelled)
			f.worker.process(context.Background(), task)
		})
	}
}

func TestShutdownCancelsBlockedPush(t *testing.T) {
	t.Parallel()
	f := newFixture(t, 2, 1)
	trip := f.trip(t, uuid.New())
	first := stale(trip)
	first.StaleSince = first.StaleSince.Add(-time.Hour)
	f.worker.queue.Enqueue(Task{Trip: first})
	f.worker.queue.Enqueue(Task{Trip: stale(f.trip(t, uuid.New()))})
	f.repo.EXPECT().Get(gomock.Any(), trip.State().ID).Return(trip, nil)
	entered := make(chan struct{})
	f.gateway.EXPECT().RequestPosition(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error { close(entered); <-ctx.Done(); return ctx.Err() })
	f.metrics.EXPECT().PositionRequest(gomock.Any(), resultError)
	f.metrics.EXPECT().PushDuration(gomock.Any(), time.Duration(0), resultError)
	f.start(t, context.Background())
	receive(t, entered)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.worker.Shutdown(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled shutdown: %v", err)
	}
	if f.worker.QueueSize() != 0 || f.worker.ActiveWorkers() != 0 {
		t.Fatal("shutdown left unfinished work")
	}
}

func TestScannerTickerIsSerialAndStopsOnCancellation(t *testing.T) {
	t.Parallel()
	f := newFixture(t, 1, 1)
	entered, release := make(chan int, 2), make(chan struct{}, 1)
	var active, maximum atomic.Int64
	calls := 0
	f.repo.EXPECT().ScanStale(gomock.Any(), f.now, time.Minute, 100, gomock.Any()).DoAndReturn(func(ctx context.Context, _ time.Time, _ time.Duration, _ int, _ func([]model.StaleTrip) bool) error {
		current := active.Add(1)
		if current > maximum.Load() {
			maximum.Store(current)
		}
		defer active.Add(-1)
		calls++
		entered <- calls
		select {
		case <-release:
			return errors.New("scan unavailable")
		case <-ctx.Done():
			return ctx.Err()
		}
	}).Times(2)
	f.metrics.EXPECT().RowsRead(gomock.Any(), int64(0)).Times(2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := f.start(t, ctx)
	ticks <- f.now
	receive(t, entered)
	ticks <- f.now
	release <- struct{}{}
	receive(t, entered)
	cancel()
	receive(t, f.worker.scanDone)
	receive(t, f.worker.workersDone)
	if maximum.Load() != 1 {
		t.Fatalf("overlapping scans: %d", maximum.Load())
	}
}
