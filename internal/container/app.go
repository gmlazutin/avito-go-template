package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"

	"github.com/gmlazutin/avito-go-template/internal/gateway/push"
	"github.com/gmlazutin/avito-go-template/internal/infra/kafka"
	"github.com/gmlazutin/avito-go-template/internal/infra/telemetry"
	"github.com/gmlazutin/avito-go-template/internal/worker/positions"
)

type App struct {
	logger          *slog.Logger
	pool            *pgxpool.Pool
	telemetry       *telemetry.Providers
	server          *http.Server
	grpcServer      *grpc.Server
	grpcAddr        string
	positions       *positions.Worker
	push            *push.Client
	publisher       *kafka.Publisher
	consumer        *kafka.Consumer
	shutdownTimeout time.Duration
}

func (a *App) Run(ctx context.Context) error {
	var listeners net.ListenConfig
	listener, err := listeners.Listen(ctx, "tcp", a.grpcAddr)
	if err != nil {
		cleanupErr := withinShutdownBudget(ctx, a.shutdownTimeout, func(shutdownCtx context.Context) error {
			a.closeResources(shutdownCtx)
			return nil
		})
		return errors.Join(fmt.Errorf("listen gRPC: %w", err), cleanupErr)
	}

	background := context.WithoutCancel(ctx)
	a.positions.Start(background)
	pollCtx, stopPoll := context.WithCancel(background)
	defer stopPoll()
	workCtx, stopWork := context.WithCancel(background)
	defer stopWork()
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		a.consumer.Run(pollCtx, workCtx)
	}()
	serverErrors := make(chan error, 2)
	var servers sync.WaitGroup
	servers.Go(func() {
		a.logger.InfoContext(ctx, "HTTP server started", "address", a.server.Addr)
		err := a.server.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- fmt.Errorf("serve HTTP: %w", err)
		}
	})
	servers.Go(func() {
		a.logger.InfoContext(ctx, "gRPC server started", "address", listener.Addr())
		err := a.grpcServer.Serve(listener)
		if err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			serverErrors <- fmt.Errorf("serve gRPC: %w", err)
		}
	})

	var resultErr error
	select {
	case resultErr = <-serverErrors:
	case <-ctx.Done():
	}
	stopPoll()
	a.logger.InfoContext(background, "shutdown started")
	shutdownErr := withinShutdownBudget(ctx, a.shutdownTimeout, func(shutdownCtx context.Context) error {
		err := a.shutdownServers(shutdownCtx)
		servers.Wait()
		close(serverErrors)
		for serveErr := range serverErrors {
			err = errors.Join(err, serveErr)
		}
		if workerErr := a.positions.Shutdown(shutdownCtx); workerErr != nil {
			err = errors.Join(err, fmt.Errorf("position worker shutdown: %w", workerErr))
		}
		select {
		case <-consumerDone:
		case <-shutdownCtx.Done():
			return errors.Join(err, shutdownCtx.Err())
		}
		a.closeResources(shutdownCtx)
		return err
	})
	if err := errors.Join(resultErr, shutdownErr); err != nil {
		return err
	}
	a.logger.InfoContext(background, "shutdown completed")
	return ctx.Err()
}

func withinShutdownBudget(ctx context.Context, timeout time.Duration, shutdown func(context.Context) error) error {
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- shutdown(shutdownCtx) }()
	select {
	case err := <-done:
		if shutdownCtx.Err() == nil {
			return err
		}
	case <-shutdownCtx.Done():
	}
	return fmt.Errorf("shutdown budget exhausted: %w", shutdownCtx.Err())
}

func (a *App) shutdownServers(ctx context.Context) error {
	grpcDone := make(chan struct{})
	go func() {
		a.grpcServer.GracefulStop()
		close(grpcDone)
	}()
	var resultErr error
	if err := a.server.Shutdown(ctx); err != nil {
		_ = a.server.Close()
		resultErr = fmt.Errorf("HTTP graceful shutdown: %w", err)
	}
	select {
	case <-grpcDone:
	case <-ctx.Done():
		a.grpcServer.Stop()
		<-grpcDone
		resultErr = errors.Join(resultErr, fmt.Errorf("gRPC graceful shutdown: %w", ctx.Err()))
	}
	return resultErr
}

func (a *App) closeResources(ctx context.Context) {
	if err := a.consumer.Close(ctx); err != nil {
		a.logger.WarnContext(ctx, "Kafka consumer shutdown failed", "error", err)
	}
	defer a.publisher.Close()
	if err := a.push.Close(); err != nil {
		a.logger.WarnContext(ctx, "push client shutdown failed", "error", err)
	}
	a.pool.Close()
	if err := a.telemetry.Shutdown(ctx); err != nil {
		a.logger.WarnContext(ctx, "telemetry shutdown failed", "error", err)
	}
}
