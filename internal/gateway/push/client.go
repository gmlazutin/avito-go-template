package push

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/gmlazutin/avito-go-template/internal/generated/push/v1"
)

type Client struct {
	conn     *grpc.ClientConn
	rpc      pushv1.PushServiceClient
	timeout  time.Duration
	logger   *slog.Logger
	duration metric.Float64Histogram
}

func New(addr string, timeout time.Duration, logger *slog.Logger, tracer trace.TracerProvider, meter metric.MeterProvider) (*Client, error) {
	if addr == "" || timeout <= 0 {
		return nil, fmt.Errorf("push gRPC address and positive timeout are required")
	}
	duration, err := meter.Meter("trip-service/push").Float64Histogram("rpc.client.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create gRPC client duration: %w", err)
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler(otelgrpc.WithTracerProvider(tracer), otelgrpc.WithMeterProvider(meter))))
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}
	return &Client{conn: conn, rpc: pushv1.NewPushServiceClient(conn), timeout: timeout, logger: logger, duration: duration}, nil
}

func (c *Client) RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	started := time.Now()
	response, err := c.rpc.SendPush(ctx, &pushv1.SendPushRequest{
		RequestId:   uuid.NewString(),
		RecipientId: driverID.String(),
		Kind:        pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data:        map[string]string{"trip_id": tripID.String()},
	})
	if err == nil && (response.GetMessageId() == "" || response.GetAcceptedAt().CheckValid() != nil) {
		err = status.Error(codes.Internal, "push response is missing valid acceptance details")
	}
	code := status.Code(err)
	c.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(
		attribute.String("rpc.method", pushv1.PushService_SendPush_FullMethodName),
		attribute.Int("rpc.grpc.status_code", int(code)),
	))
	if err != nil {
		c.logger.DebugContext(ctx, "push gRPC request failed", "grpc.code", code.String())
		return fmt.Errorf("send position push (%s): %w", code, err)
	}
	return nil
}

func (c *Client) Close() error { return c.conn.Close() }
