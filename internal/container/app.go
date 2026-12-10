package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gmlazutin/avito-go-template/internal/gateway/push"
	"github.com/gmlazutin/avito-go-template/internal/infra/telemetry"
	"github.com/gmlazutin/avito-go-template/internal/worker/positions"
)

type App struct {
	logger          *slog.Logger
	pool            *pgxpool.Pool
	telemetry       *telemetry.Providers
	server          *http.Server
	positions       *positions.Worker
	push            *push.Client
	shutdownTimeout time.Duration
}

func (a *App) Run(ctx context.Context) error {
	a.positions.Start(context.WithoutCancel(ctx))
	serverErrors := make(chan error, 1)
	go func() {
		a.logger.InfoContext(ctx, "HTTP server started", "address", a.server.Addr)
		serverErrors <- a.server.ListenAndServe()
	}()

	var resultErr error
	serverStopped := false
	select {
	case err := <-serverErrors:
		serverStopped = true
		if !errors.Is(err, http.ErrServerClosed) {
			resultErr = fmt.Errorf("serve HTTP: %w", err)
		}
	case <-ctx.Done():
	}
	a.logger.InfoContext(context.WithoutCancel(ctx), "shutdown started")

	shutdownCtx, cancelShutdown := context.WithTimeout(context.WithoutCancel(ctx), a.shutdownTimeout)
	defer cancelShutdown()
	if err := a.server.Shutdown(shutdownCtx); err != nil {
		_ = a.server.Close()
		resultErr = errors.Join(resultErr, fmt.Errorf("HTTP graceful shutdown: %w", err))
	}
	if !serverStopped {
		if err := <-serverErrors; err != nil && !errors.Is(err, http.ErrServerClosed) {
			resultErr = errors.Join(resultErr, fmt.Errorf("serve HTTP: %w", err))
		}
	}
	if err := a.positions.Shutdown(shutdownCtx); err != nil {
		resultErr = errors.Join(resultErr, fmt.Errorf("position worker shutdown: %w", err))
	}
	a.push.Close()
	a.pool.Close()
	if err := a.telemetry.Shutdown(shutdownCtx); err != nil {
		a.logger.WarnContext(shutdownCtx, "telemetry shutdown failed", "error", err)
	}
	if resultErr != nil {
		return resultErr
	}
	a.logger.InfoContext(context.WithoutCancel(ctx), "shutdown completed")
	return ctx.Err()
}
