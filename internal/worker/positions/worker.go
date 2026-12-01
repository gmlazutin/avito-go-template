package positions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/model"
)

const (
	resultSuccess   = "success"
	resultError     = "error"
	resultCancelled = "cancelled"
)

type Config struct {
	CheckInterval  time.Duration
	StaleAfter     time.Duration
	RequestTimeout time.Duration
	Workers        int
	QueueSize      int
	ScanBatchSize  int
}

type Worker struct {
	cfg         Config
	repository  tripRepository
	gateway     PushGateway
	clock       clock
	logger      logger
	metrics     metrics
	tracer      trace.Tracer
	queue       *Queue
	active      atomic.Int64
	cancelScan  context.CancelFunc
	cancelWork  context.CancelFunc
	scanDone    chan struct{}
	workersDone chan struct{}
}

func New(cfg Config, repository tripRepository, gateway PushGateway, clock clock, logger logger, metrics metrics, tracer trace.Tracer) (*Worker, error) {
	if cfg.CheckInterval <= 0 || cfg.StaleAfter <= 0 || cfg.RequestTimeout <= 0 || cfg.Workers <= 0 || cfg.ScanBatchSize <= 0 {
		return nil, fmt.Errorf("position worker intervals, timeouts, worker count and batch size must be positive")
	}
	queue, err := NewQueue(cfg.QueueSize)
	if err != nil {
		return nil, err
	}
	return &Worker{
		cfg:         cfg,
		repository:  repository,
		gateway:     gateway,
		clock:       clock,
		logger:      logger,
		metrics:     metrics,
		tracer:      tracer,
		queue:       queue,
		scanDone:    make(chan struct{}),
		workersDone: make(chan struct{}),
	}, nil
}

func (w *Worker) Start(ctx context.Context) {
	scanCtx, cancelScan := context.WithCancel(ctx)
	workCtx, cancelWork := context.WithCancel(context.WithoutCancel(ctx))
	w.cancelScan = cancelScan
	w.cancelWork = cancelWork
	var workers sync.WaitGroup
	for range w.cfg.Workers {
		workers.Go(func() { w.work(workCtx) })
	}
	go func() {
		workers.Wait()
		cancelWork()
		close(w.workersDone)
	}()
	go func() {
		defer close(w.scanDone)
		defer w.queue.Close()
		defer cancelScan()
		w.scan(scanCtx)
	}()
}

func (w *Worker) Shutdown(ctx context.Context) error {
	w.cancelScan()
	if err := wait(ctx, w.scanDone); err != nil {
		return w.abort(ctx, err)
	}
	if err := wait(ctx, w.workersDone); err != nil {
		return w.abort(ctx, err)
	}
	return nil
}

func wait(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Worker) abort(ctx context.Context, err error) error {
	w.cancelWork()
	w.queue.Abort()
	<-w.scanDone
	<-w.workersDone
	w.logger.LogAttrs(context.WithoutCancel(ctx), slog.LevelWarn, "position worker shutdown budget exhausted")
	return err
}

func (w *Worker) QueueSize() int       { return w.queue.Len() }
func (w *Worker) ActiveWorkers() int64 { return w.active.Load() }

func (w *Worker) Cancel(ctx context.Context, id uuid.UUID) {
	if w.queue.Cancel(id) {
		w.metrics.PositionRequest(ctx, resultCancelled)
	}
}

func (w *Worker) scan(ctx context.Context) {
	ticker := w.clock.NewTicker(w.cfg.CheckInterval)
	defer ticker.Stop()
	w.logger.LogAttrs(ctx, slog.LevelInfo, "position scanner started")
	defer w.logger.LogAttrs(context.WithoutCancel(ctx), slog.LevelInfo, "position scanner stopped")
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C():
			if ctx.Err() != nil {
				return
			}
			w.check(ctx)
		}
	}
}

func (w *Worker) check(ctx context.Context) {
	ctx, span := w.tracer.Start(ctx, "positions.scan")
	defer span.End()
	var rows int64
	err := w.repository.ScanStale(ctx, w.clock.Now(), w.cfg.StaleAfter, w.cfg.ScanBatchSize, func(batch []model.StaleTrip) bool {
		rows += int64(len(batch))
		for _, trip := range batch {
			if ctx.Err() != nil {
				return false
			}
			result := w.queue.Enqueue(Task{Trip: trip, scanSpan: span.SpanContext()})
			switch result.Status {
			case Closed:
				return false
			case Dropped:
				w.dropped(ctx, trip.TripID)
				return false
			default:
				w.metrics.StaleCheck(ctx, string(result.Status))
				if result.Evicted != nil {
					w.dropped(ctx, result.Evicted.Trip.TripID)
					return false
				}
			}
		}
		return true
	})
	w.metrics.RowsRead(ctx, rows)
	if err != nil && ctx.Err() == nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "scan stale trips failed")
		w.logger.LogAttrs(ctx, slog.LevelError, "scan stale trips failed", slog.Any("error", err))
	}
}

func (w *Worker) dropped(ctx context.Context, id uuid.UUID) {
	w.metrics.StaleCheck(ctx, string(Dropped))
	w.logger.LogAttrs(ctx, slog.LevelWarn, "position queue full; task dropped", slog.String("trip_id", id.String()))
}

func (w *Worker) work(ctx context.Context) {
	w.logger.LogAttrs(ctx, slog.LevelInfo, "position worker started")
	defer w.logger.LogAttrs(context.WithoutCancel(ctx), slog.LevelInfo, "position worker stopped")
	for {
		task, ok := w.queue.Next()
		if !ok {
			return
		}
		if ctx.Err() == nil {
			w.process(ctx, task)
		}
		w.queue.Done(task)
	}
}

func (w *Worker) process(ctx context.Context, task Task) {
	options := []trace.SpanStartOption{trace.WithNewRoot(), trace.WithAttributes(attribute.String("trip_id", task.Trip.TripID.String()))}
	if task.scanSpan.IsValid() {
		options = append(options, trace.WithLinks(trace.Link{SpanContext: task.scanSpan}))
	}
	ctx, span := w.tracer.Start(ctx, "positions.request", options...)
	defer span.End()
	ctx, cancel := context.WithTimeout(ctx, w.cfg.RequestTimeout)
	defer cancel()
	w.active.Add(1)
	defer w.active.Add(-1)
	trip, err := w.repository.Get(ctx, task.Trip.TripID)
	if errors.Is(err, domaintrip.ErrTripNotFound) {
		w.metrics.PositionRequest(ctx, resultCancelled)
		return
	}
	if err != nil {
		w.failed(ctx, span, err)
		return
	}
	if !trip.NeedsPosition(w.clock.Now(), w.cfg.StaleAfter) {
		w.metrics.PositionRequest(ctx, resultCancelled)
		return
	}
	started := w.clock.Now()
	err = w.gateway.RequestPosition(ctx, trip.State().DriverID, task.Trip.TripID)
	result := resultSuccess
	if err != nil {
		result = resultError
		w.failed(ctx, span, err)
	} else {
		w.metrics.PositionRequest(ctx, resultSuccess)
	}
	w.metrics.PushDuration(ctx, w.clock.Now().Sub(started), result)
}

func (w *Worker) failed(ctx context.Context, span trace.Span, err error) {
	span.RecordError(err)
	span.SetStatus(codes.Error, "request position failed")
	w.metrics.PositionRequest(ctx, resultError)
	w.logger.LogAttrs(ctx, slog.LevelWarn, "request position failed", slog.Any("error", err))
}
