package container

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gmlazutin/avito-go-template/internal/config"
	"github.com/gmlazutin/avito-go-template/internal/gateway/push"
	"github.com/gmlazutin/avito-go-template/internal/gateway/tripevents"
	grpcserver "github.com/gmlazutin/avito-go-template/internal/grpc"
	grpctrip "github.com/gmlazutin/avito-go-template/internal/grpc/trip"
	grpcaddposition "github.com/gmlazutin/avito-go-template/internal/grpc/trip/addposition"
	grpccreate "github.com/gmlazutin/avito-go-template/internal/grpc/trip/create"
	grpcfinish "github.com/gmlazutin/avito-go-template/internal/grpc/trip/finish"
	grpcget "github.com/gmlazutin/avito-go-template/internal/grpc/trip/get"
	grpclistpositions "github.com/gmlazutin/avito-go-template/internal/grpc/trip/listpositions"
	"github.com/gmlazutin/avito-go-template/internal/http/router"
	tripcreatehandler "github.com/gmlazutin/avito-go-template/internal/http/trip/create"
	tripfinishhandler "github.com/gmlazutin/avito-go-template/internal/http/trip/finish"
	tripgethandler "github.com/gmlazutin/avito-go-template/internal/http/trip/get"
	positioncreatehandler "github.com/gmlazutin/avito-go-template/internal/http/trip/position/create"
	positionlisthandler "github.com/gmlazutin/avito-go-template/internal/http/trip/position/list"
	infrapostgres "github.com/gmlazutin/avito-go-template/internal/infra/postgres"
	"github.com/gmlazutin/avito-go-template/internal/infra/postgres/transaction"
	"github.com/gmlazutin/avito-go-template/internal/infra/telemetry"
	triprepository "github.com/gmlazutin/avito-go-template/internal/repository/trip"
	tripcreate "github.com/gmlazutin/avito-go-template/internal/usecase/trip/create"
	tripfinish "github.com/gmlazutin/avito-go-template/internal/usecase/trip/finish"
	tripget "github.com/gmlazutin/avito-go-template/internal/usecase/trip/get"
	positioncreate "github.com/gmlazutin/avito-go-template/internal/usecase/trip/position/create"
	positionlist "github.com/gmlazutin/avito-go-template/internal/usecase/trip/position/list"
	"github.com/gmlazutin/avito-go-template/internal/worker/positions"
)

const ServiceName = "trip-service"

var ServiceVersion = "dev"

type systemClock struct{}

func (systemClock) Now() time.Time {
	return time.Now()
}

type uuidGenerator struct{}

func (uuidGenerator) New() uuid.UUID {
	return uuid.New()
}

func New(ctx context.Context, cfg *config.Config) (*App, error) {
	logger := telemetry.NewLogger(ServiceName, cfg.LogLevel)
	providers, err := telemetry.NewProviders(ctx, telemetry.Config{
		ServiceName: cfg.OTelServiceName,
		Version:     ServiceVersion,
		Protocol:    cfg.OTelProtocol,
		Sampler:     cfg.OTelTracesSampler,
	})
	if err != nil {
		return nil, fmt.Errorf("initialize telemetry: %w", err)
	}
	pgxTracer := telemetry.NewPostgresTracer(
		otelpgx.WithTracerProvider(providers.TracerProvider()),
		otelpgx.WithMeterProvider(providers.MeterProvider()),
		otelpgx.WithMetricOperationName(otelpgx.SQLOperationName),
	)
	pool, err := infrapostgres.NewPool(ctx, infrapostgres.PoolConfig{
		URL:            cfg.DatabaseURL,
		MaxConns:       cfg.DatabaseMaxConns,
		MinConns:       cfg.DatabaseMinConns,
		MaxLifetime:    cfg.DatabaseMaxLifetime,
		ConnectTimeout: cfg.DatabaseConnectTimeout,
		QueryTimeout:   cfg.DatabaseQueryTimeout,
		Configure: func(poolConfig *pgxpool.Config) {
			poolConfig.ConnConfig.Tracer = pgxTracer
		},
	})
	if err != nil {
		shutdownProviders(ctx, providers, cfg.ShutdownTimeout)
		return nil, err
	}
	if err := otelpgx.RecordStats(pool, otelpgx.WithStatsMeterProvider(providers.MeterProvider())); err != nil {
		pool.Close()
		shutdownProviders(ctx, providers, cfg.ShutdownTimeout)
		return nil, fmt.Errorf("record PostgreSQL pool metrics: %w", err)
	}

	repository := triprepository.NewRepository(pool, cfg.DatabaseQueryTimeout)
	activeTrips, err := repository.CountActive(ctx)
	if err != nil {
		logger.WarnContext(ctx, "active trips metric initialized with zero", telemetry.Error(err))
		activeTrips = 0
	}
	tripMetrics, err := telemetry.NewTripMetrics(providers.MeterProvider(), activeTrips)
	if err != nil {
		pool.Close()
		shutdownProviders(ctx, providers, cfg.ShutdownTimeout)
		return nil, fmt.Errorf("create trip metrics: %w", err)
	}
	txManager := transaction.NewManager(pool, cfg.DatabaseQueryTimeout)
	positionWorker, pushClient, positionMetrics, err := newPositionWorker(cfg, repository, logger, providers)
	if err != nil {
		pool.Close()
		shutdownProviders(ctx, providers, cfg.ShutdownTimeout)
		return nil, err
	}
	clock := systemClock{}
	createUseCase := tripcreate.New(repository, txManager, clock, uuidGenerator{}, logger, tripMetrics)
	getUseCase := tripget.New(repository)
	publisher, consumer, kafkaMetrics, err := newKafka(cfg, providers, logger, repository, createUseCase)
	if err != nil {
		_ = pushClient.Close()
		pool.Close()
		shutdownProviders(ctx, providers, cfg.ShutdownTimeout)
		return nil, err
	}
	ready := false
	defer func() {
		if !ready {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
			defer cancel()
			_ = consumer.Close(closeCtx)
			publisher.Close()
		}
	}()
	events := tripevents.New(cfg.TripEventsTopic, publisher, kafkaMetrics)
	finishUseCase := tripfinish.NewPublishing(tripfinish.New(repository, txManager, clock, logger, tripMetrics), events)
	addPositionUseCase := positioncreate.New(repository, txManager, clock, positionWorker, positionMetrics)
	listPositionsUseCase := positionlist.New(repository)
	grpcService := &grpctrip.Server{
		Creator:        grpccreate.New(createUseCase),
		Getter:         grpcget.New(getUseCase),
		Finisher:       grpcfinish.New(finishUseCase),
		PositionAdder:  grpcaddposition.New(addPositionUseCase),
		PositionLister: grpclistpositions.New(listPositionsUseCase),
	}
	grpcServer, err := grpcserver.New(grpcService, logger, providers.TracerProvider(), providers.MeterProvider())
	if err != nil {
		_ = pushClient.Close()
		pool.Close()
		shutdownProviders(ctx, providers, cfg.ShutdownTimeout)
		return nil, err
	}

	server := router.NewServer(
		tripcreatehandler.NewHandler(createUseCase),
		tripgethandler.NewHandler(getUseCase),
		tripfinishhandler.NewHandler(finishUseCase),
		positioncreatehandler.NewHandler(addPositionUseCase),
		positionlisthandler.NewHandler(listPositionsUseCase),
		pool,
		cfg.DatabaseQueryTimeout,
	)
	httpHandler, err := router.New(server, logger, providers.TracerProvider(), providers.MeterProvider())
	if err != nil {
		_ = pushClient.Close()
		pool.Close()
		shutdownProviders(ctx, providers, cfg.ShutdownTimeout)
		return nil, fmt.Errorf("create HTTP router: %w", err)
	}

	ready = true
	return &App{
		logger:     logger,
		pool:       pool,
		telemetry:  providers,
		positions:  positionWorker,
		push:       pushClient,
		publisher:  publisher,
		consumer:   consumer,
		grpcServer: grpcServer,
		grpcAddr:   cfg.GRPCAddr,
		server: &http.Server{
			Addr:              cfg.HTTPAddr,
			Handler:           httpHandler,
			ReadTimeout:       cfg.HTTPReadTimeout,
			ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
			WriteTimeout:      cfg.HTTPWriteTimeout,
			IdleTimeout:       cfg.HTTPIdleTimeout,
		},
		shutdownTimeout: cfg.ShutdownTimeout,
	}, nil
}

func BootstrapLogger() *slog.Logger {
	return telemetry.NewLogger(ServiceName, slog.LevelInfo)
}

func newPositionWorker(cfg *config.Config, repository *triprepository.Repository, logger *slog.Logger, providers *telemetry.Providers) (*positions.Worker, *push.Client, *telemetry.PositionMetrics, error) {
	metrics, err := telemetry.NewPositionMetrics(providers.MeterProvider())
	if err != nil {
		return nil, nil, nil, err
	}
	client, err := push.New(cfg.PushGRPCAddr, cfg.PushRequestTimeout, logger, providers.TracerProvider(), providers.MeterProvider())
	if err != nil {
		return nil, nil, nil, err
	}
	worker, err := positions.New(positions.Config{
		CheckInterval:  cfg.PositionCheckInterval,
		StaleAfter:     cfg.PositionStaleAfter,
		RequestTimeout: cfg.PushRequestTimeout,
		Workers:        cfg.PositionWorkers,
		QueueSize:      cfg.PositionQueueSize,
		ScanBatchSize:  cfg.PositionScanBatchSize,
	}, repository, client, positions.RealClock{}, logger, metrics, providers.TracerProvider().Tracer("trip-service/positions"))
	if err != nil {
		_ = client.Close()
		return nil, nil, nil, err
	}
	if err := metrics.ObserveState(worker.QueueSize, worker.ActiveWorkers); err != nil {
		_ = client.Close()
		return nil, nil, nil, err
	}
	return worker, client, metrics, nil
}

func shutdownProviders(ctx context.Context, providers *telemetry.Providers, timeout time.Duration) {
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	_ = providers.Shutdown(shutdownCtx)
}
