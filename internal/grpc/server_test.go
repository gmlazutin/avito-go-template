package grpcserver_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	reflectionv1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/generated/trip/v1"
	grpcserver "github.com/gmlazutin/avito-go-template/internal/grpc"
	grpctrip "github.com/gmlazutin/avito-go-template/internal/grpc/trip"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/addposition"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/create"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/finish"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/get"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/listpositions"
)

//go:generate go tool mockgen -source trip/create/handler.go -destination create_mock_test.go -package grpcserver_test -mock_names useCase=Mockcreator
//go:generate go tool mockgen -source trip/get/handler.go -destination get_mock_test.go -package grpcserver_test -mock_names useCase=MocktripAction
//go:generate go tool mockgen -source trip/addposition/handler.go -destination addposition_mock_test.go -package grpcserver_test -mock_names useCase=MockpositionAdder
//go:generate go tool mockgen -source trip/listpositions/handler.go -destination listpositions_mock_test.go -package grpcserver_test -mock_names useCase=MockpositionLister

func TestTripRPCs(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	client, creator, getter, finisher, adder, lister := newTripServer(t, ctrl)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	id := uuid.New()
	input := domain.NewTrip{UserID: uuid.New(), DriverID: uuid.New(), Price: 100, StartPoint: domain.Coordinates{Latitude: 1, Longitude: 2}}
	active, err := domain.New(id, input, now)
	if err != nil {
		t.Fatal(err)
	}
	completed := active
	if err := completed.Finish(now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	point := domain.Position{ID: 1, TripID: id, Coordinates: input.StartPoint, RecordedAt: now}

	creator.EXPECT().Execute(gomock.Any(), input, nil).Return(active, true, nil)
	getter.EXPECT().Execute(gomock.Any(), id).Return(active, nil)
	finisher.EXPECT().Execute(gomock.Any(), id).Return(completed, nil)
	adder.EXPECT().Execute(gomock.Any(), id, input.StartPoint, now).Return(point, nil)
	from := now.Add(-time.Minute)
	lister.EXPECT().Execute(gomock.Any(), id, domain.PositionFilter{From: &from, To: &now, Limit: 10}).Return([]domain.Position{point}, nil)

	created, err := client.CreateTrip(ctx, &tripv1.CreateTripRequest{
		UserId: input.UserID.String(), DriverId: input.DriverID.String(), Price: input.Price,
		StartPoint: &tripv1.Coordinates{Latitude: 1, Longitude: 2}, EndPoint: &tripv1.Coordinates{},
	})
	if err != nil || created.GetId() != id.String() || created.GetFinishedAt() != nil || created.GetLastPositionAt() != nil || !created.GetStartedAt().AsTime().Equal(now) {
		t.Fatalf("create: %v, %v", created, err)
	}
	got, err := client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: id.String()})
	if err != nil || got.GetStatus() != tripv1.TripStatus_TRIP_STATUS_ACTIVE {
		t.Fatalf("get: %v, %v", got, err)
	}
	done, err := client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: id.String()})
	if err != nil || done.GetStatus() != tripv1.TripStatus_TRIP_STATUS_COMPLETED || !done.GetFinishedAt().AsTime().Equal(now.Add(time.Minute)) {
		t.Fatalf("finish: %v, %v", done, err)
	}
	added, err := client.AddPosition(ctx, &tripv1.AddPositionRequest{TripId: id.String(), Coordinates: &tripv1.Coordinates{Latitude: 1, Longitude: 2}, RecordedAt: timestamppb.New(now)})
	if err != nil || added.GetId() != point.ID || added.GetTripId() != id.String() || !added.GetRecordedAt().AsTime().Equal(now) {
		t.Fatalf("add position: %v, %v", added, err)
	}
	points, err := client.ListPositions(ctx, &tripv1.ListPositionsRequest{
		TripId: id.String(), From: timestamppb.New(from), To: timestamppb.New(now), Limit: 10,
	})
	if err != nil || len(points.GetPositions()) != 1 || points.GetPositions()[0].GetId() != point.ID {
		t.Fatalf("list positions: %v, %v", points, err)
	}
}

func TestTripErrors(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	client, creator, getter, finisher, adder, lister := newTripServer(t, ctrl)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	id := uuid.New()
	createReq := &tripv1.CreateTripRequest{
		UserId: uuid.NewString(), DriverId: uuid.NewString(),
		StartPoint: &tripv1.Coordinates{}, EndPoint: &tripv1.Coordinates{},
	}
	getReq := &tripv1.GetTripRequest{TripId: id.String()}
	finishReq := &tripv1.FinishTripRequest{TripId: id.String()}
	addReq := &tripv1.AddPositionRequest{TripId: id.String(), Coordinates: &tripv1.Coordinates{}, RecordedAt: timestamppb.Now()}
	listReq := &tripv1.ListPositionsRequest{TripId: id.String()}
	notFound := fmt.Errorf("read: %w", domain.ErrTripNotFound)
	cases := []struct {
		name      string
		invalid   func() error
		call      func(error) error
		notFound  bool
		completed bool
		busy      bool
	}{
		{
			name: "CreateTrip",
			invalid: func() error {
				_, err := client.CreateTrip(ctx, &tripv1.CreateTripRequest{})
				return err
			},
			call: func(cause error) error {
				creator.EXPECT().Execute(gomock.Any(), gomock.Any(), nil).Return(domain.Trip{}, false, cause)
				_, err := client.CreateTrip(ctx, createReq)
				return err
			},
			busy: true,
		},
		{
			name: "GetTrip",
			invalid: func() error {
				_, err := client.GetTrip(ctx, &tripv1.GetTripRequest{})
				return err
			},
			call: func(cause error) error {
				getter.EXPECT().Execute(gomock.Any(), id).Return(domain.Trip{}, cause)
				_, err := client.GetTrip(ctx, getReq)
				return err
			},
			notFound: true,
		},
		{
			name: "FinishTrip",
			invalid: func() error {
				_, err := client.FinishTrip(ctx, &tripv1.FinishTripRequest{})
				return err
			},
			call: func(cause error) error {
				finisher.EXPECT().Execute(gomock.Any(), id).Return(domain.Trip{}, cause)
				_, err := client.FinishTrip(ctx, finishReq)
				return err
			},
			notFound: true, completed: true,
		},
		{
			name: "AddPosition",
			invalid: func() error {
				_, err := client.AddPosition(ctx, &tripv1.AddPositionRequest{TripId: id.String(), Coordinates: &tripv1.Coordinates{}})
				return err
			},
			call: func(cause error) error {
				adder.EXPECT().Execute(gomock.Any(), id, gomock.Any(), gomock.Any()).Return(domain.Position{}, cause)
				_, err := client.AddPosition(ctx, addReq)
				return err
			},
			notFound: true, completed: true,
		},
		{
			name: "ListPositions",
			invalid: func() error {
				_, err := client.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: id.String(), Limit: -1})
				return err
			},
			call: func(cause error) error {
				lister.EXPECT().Execute(gomock.Any(), id, domain.PositionFilter{}).Return(nil, cause)
				_, err := client.ListPositions(ctx, listReq)
				return err
			},
			notFound: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expectCode(t, tc.invalid(), codes.InvalidArgument)
			if tc.notFound {
				expectCode(t, tc.call(notFound), codes.NotFound)
			}
			if tc.completed {
				expectCode(t, tc.call(domain.ErrTripCompleted), codes.FailedPrecondition)
			}
			if tc.busy {
				expectCode(t, tc.call(domain.ErrDriverBusy), codes.AlreadyExists)
			}
			err := tc.call(errors.New("private database detail"))
			expectCode(t, err, codes.Internal)
			if status.Convert(err).Message() != "internal error" {
				t.Fatalf("unsafe internal error: %v", err)
			}
		})
	}
}

func expectCode(t *testing.T, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}

func TestHealthAndReflection(t *testing.T) {
	t.Parallel()
	conn := startServer(t, &grpctrip.Server{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	health, err := healthv1.NewHealthClient(conn).Check(ctx, &healthv1.HealthCheckRequest{Service: tripv1.TripService_ServiceDesc.ServiceName})
	if err != nil || health.GetStatus() != healthv1.HealthCheckResponse_SERVING {
		t.Fatalf("health: %v, %v", health, err)
	}
	stream, err := reflectionv1.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&reflectionv1.ServerReflectionRequest{MessageRequest: &reflectionv1.ServerReflectionRequest_ListServices{}}); err != nil {
		t.Fatal(err)
	}
	response, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	for _, svc := range response.GetListServicesResponse().GetService() {
		if svc.GetName() == tripv1.TripService_ServiceDesc.ServiceName {
			return
		}
	}
	t.Fatalf("trip service missing in reflection: %v", response)
}

func newTripServer(t *testing.T, ctrl *gomock.Controller) (tripv1.TripServiceClient, *Mockcreator, *MocktripAction, *MocktripAction, *MockpositionAdder, *MockpositionLister) {
	t.Helper()
	creator, getter, finisher := NewMockcreator(ctrl), NewMocktripAction(ctrl), NewMocktripAction(ctrl)
	adder, lister := NewMockpositionAdder(ctrl), NewMockpositionLister(ctrl)
	conn := startServer(t, &grpctrip.Server{
		Creator: create.New(creator), Getter: get.New(getter), Finisher: finish.New(finisher),
		PositionAdder: addposition.New(adder), PositionLister: listpositions.New(lister),
	})
	return tripv1.NewTripServiceClient(conn), creator, getter, finisher, adder, lister
}

func startServer(t *testing.T, service tripv1.TripServiceServer) *grpc.ClientConn {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server, err := grpcserver.New(service, slog.New(slog.NewTextHandler(io.Discard, nil)), tracenoop.NewTracerProvider(), metricnoop.NewMeterProvider())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); <-done })
	conn, err := grpc.NewClient("passthrough:///test", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	return conn
}

func TestPanicReturnsInternalAndServerContinues(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	client, _, getter, _, _, _ := newTripServer(t, ctrl)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	id := uuid.New()
	gomock.InOrder(
		getter.EXPECT().Execute(gomock.Any(), id).Do(func(context.Context, uuid.UUID) { panic("private panic") }),
		getter.EXPECT().Execute(gomock.Any(), id).Return(domain.Trip{}, domain.ErrTripNotFound),
	)
	req := &tripv1.GetTripRequest{TripId: id.String()}
	if _, err := client.GetTrip(ctx, req); status.Code(err) != codes.Internal || status.Convert(err).Message() != "internal error" {
		t.Fatalf("expected sanitized panic, got %v", err)
	}
	if _, err := client.GetTrip(ctx, req); status.Code(err) != codes.NotFound {
		t.Fatalf("RPC after panic: %v", err)
	}
}
