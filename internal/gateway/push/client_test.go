package push_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/gmlazutin/avito-go-template/internal/gateway/push"
	"github.com/gmlazutin/avito-go-template/internal/generated/push/v1"
	"github.com/gmlazutin/avito-go-template/internal/worker/positions"
)

var _ positions.PushGateway = (*push.Client)(nil)

type stub struct {
	pushv1.UnimplementedPushServiceServer
	send func(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error)
}

func (s stub) SendPush(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	return s.send(ctx, req)
}

func TestRequestPosition(t *testing.T) {
	t.Parallel()
	driverID, tripID := uuid.New(), uuid.New()
	client := startClient(t, time.Second, stub{send: func(_ context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
		if _, err := uuid.Parse(req.GetRequestId()); err != nil || req.GetRecipientId() != driverID.String() || req.GetKind() != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION || req.GetData()["trip_id"] != tripID.String() {
			t.Errorf("unexpected push: %v", req)
		}
		return &pushv1.SendPushResponse{MessageId: "accepted", AcceptedAt: timestamppb.Now()}, nil
	}})
	if err := client.RequestPosition(context.Background(), driverID, tripID); err != nil {
		t.Fatal(err)
	}
}

func TestRequestPositionCodes(t *testing.T) {
	t.Parallel()
	for _, code := range []codes.Code{codes.Unavailable, codes.ResourceExhausted, codes.DeadlineExceeded, codes.Internal} {
		t.Run(code.String(), func(t *testing.T) {
			t.Parallel()
			client := startClient(t, time.Second, stub{send: func(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
				if code == codes.Internal {
					return &pushv1.SendPushResponse{}, nil
				}
				return nil, status.Error(code, "test response")
			}})
			if err := client.RequestPosition(context.Background(), uuid.New(), uuid.New()); status.Code(err) != code {
				t.Fatalf("expected %s, got %v", code, err)
			}
		})
	}
}

func TestRequestPositionTimeout(t *testing.T) {
	t.Parallel()
	client := startClient(t, 50*time.Millisecond, stub{send: func(ctx context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	if err := client.RequestPosition(context.Background(), uuid.New(), uuid.New()); status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("expected deadline, got %v", err)
	}
}

func startClient(t *testing.T, timeout time.Duration, service stub) *push.Client {
	t.Helper()
	var lc net.ListenConfig
	listener, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	pushv1.RegisterPushServiceServer(server, service)
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); <-done })
	client, err := push.New(listener.Addr().String(), timeout, slog.New(slog.NewTextHandler(io.Discard, nil)), tracenoop.NewTracerProvider(), noop.NewMeterProvider())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}
