package grpcserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	domain "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/generated/trip/v1"
)

func New(service tripv1.TripServiceServer, logger *slog.Logger, tracer trace.TracerProvider, meter metric.MeterProvider) (*grpc.Server, error) {
	duration, err := meter.Meter("trip-service/grpc").Float64Histogram("rpc.server.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create gRPC server duration: %w", err)
	}
	server := grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler(otelgrpc.WithTracerProvider(tracer), otelgrpc.WithMeterProvider(meter))),
		grpc.ChainUnaryInterceptor(observe(logger, duration), recoverPanic),
	)
	tripv1.RegisterTripServiceServer(server, service)
	healthServer := health.NewServer()
	healthServer.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	healthv1.RegisterHealthServer(server, healthServer)
	reflection.Register(server)
	return server, nil
}

func observe(logger *slog.Logger, duration metric.Float64Histogram) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		started := time.Now()
		res, err := next(ctx, req)
		mapped := mapError(err)
		elapsed := time.Since(started)
		code := status.Code(mapped)
		duration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(attribute.String("rpc.method", info.FullMethod), attribute.Int("rpc.grpc.status_code", int(code))))
		attrs := []slog.Attr{slog.String("method", info.FullMethod), slog.String("code", code.String()), slog.Duration("duration", elapsed)}
		level := slog.LevelInfo
		if code == codes.Internal {
			level = slog.LevelError
			attrs = append(attrs, slog.Any("error", err))
			var failure *panicError
			if errors.As(err, &failure) {
				attrs = append(attrs, slog.String("stack", failure.stack))
			}
		}
		logger.LogAttrs(ctx, level, "grpc request handled", attrs...)
		return res, mapped
	}
}

type panicError struct {
	value any
	stack string
}

func (e *panicError) Error() string { return fmt.Sprintf("panic recovered: %v", e.value) }

func recoverPanic(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (res any, err error) {
	defer func() {
		if value := recover(); value != nil {
			err = &panicError{value: value, stack: string(debug.Stack())}
		}
	}()
	return next(ctx, req)
}

func mapError(err error) error {
	var invalid *domain.ValidationError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &invalid):
		return status.Error(codes.InvalidArgument, invalid.Error())
	case errors.Is(err, domain.ErrTripNotFound):
		return status.Error(codes.NotFound, domain.ErrTripNotFound.Error())
	case errors.Is(err, domain.ErrTripCompleted):
		return status.Error(codes.FailedPrecondition, domain.ErrTripCompleted.Error())
	case errors.Is(err, domain.ErrDriverBusy), errors.Is(err, domain.ErrIdempotencyConflict):
		return status.Error(codes.AlreadyExists, "trip creation conflict")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	default:
		if rpcStatus, ok := status.FromError(err); ok && rpcStatus.Code() != codes.Internal {
			return rpcStatus.Err()
		}
		return status.Error(codes.Internal, "internal error")
	}
}
