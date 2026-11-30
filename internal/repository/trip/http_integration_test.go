//go:build integration

package trip_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/gmlazutin/avito-go-template/internal/api/httpv1/gen"
	"github.com/gmlazutin/avito-go-template/internal/http/router"
	tripcreatehandler "github.com/gmlazutin/avito-go-template/internal/http/trip/create"
	tripfinishhandler "github.com/gmlazutin/avito-go-template/internal/http/trip/finish"
	tripgethandler "github.com/gmlazutin/avito-go-template/internal/http/trip/get"
	positioncreatehandler "github.com/gmlazutin/avito-go-template/internal/http/trip/position/create"
	positionlisthandler "github.com/gmlazutin/avito-go-template/internal/http/trip/position/list"
	"github.com/gmlazutin/avito-go-template/internal/infra/telemetry"
	tripcreate "github.com/gmlazutin/avito-go-template/internal/usecase/trip/create"
	tripfinish "github.com/gmlazutin/avito-go-template/internal/usecase/trip/finish"
	tripget "github.com/gmlazutin/avito-go-template/internal/usecase/trip/get"
	positioncreate "github.com/gmlazutin/avito-go-template/internal/usecase/trip/position/create"
	positionlist "github.com/gmlazutin/avito-go-template/internal/usecase/trip/position/list"
)

func TestHTTPDriverBusyAndReuseAfterFinish(t *testing.T) {
	t.Parallel()
	pool, handler, driverID := newTripHTTPFixture(t)
	body := tripRequestBody(driverID)
	first := tripHTTPRequest(handler, "/api/v1/trips", body)
	assertHTTPStatus(t, first, http.StatusCreated)
	var created httpv1gen.Trip
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created trip: %v", err)
	}
	if created.EndPoint.Latitude != 0 || created.EndPoint.Longitude != -180 {
		t.Fatalf("boundary coordinates changed: %+v", created.EndPoint)
	}

	second := tripHTTPRequest(handler, "/api/v1/trips", body)
	assertDriverBusyProblem(t, second)
	assertDriverRows(t, pool, driverID, 1, 1)

	finished := tripHTTPRequest(handler, "/api/v1/trips/"+created.Id.String()+"/finish", "")
	assertHTTPStatus(t, finished, http.StatusOK)
	third := tripHTTPRequest(handler, "/api/v1/trips", body)
	assertHTTPStatus(t, third, http.StatusCreated)
	assertDriverRows(t, pool, driverID, 2, 3)
}

func TestHTTPConcurrentDriverBusy(t *testing.T) {
	t.Parallel()
	pool, handler, driverID := newTripHTTPFixture(t)
	body := tripRequestBody(driverID)
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			<-start
			responses <- tripHTTPRequest(handler, "/api/v1/trips", body)
		}()
	}
	close(start)
	statuses := make(map[int]int)
	for range 2 {
		response := <-responses
		statuses[response.Code]++
		if response.Code == http.StatusConflict {
			assertDriverBusyProblem(t, response)
		}
	}
	if statuses[http.StatusCreated] != 1 || statuses[http.StatusConflict] != 1 {
		t.Fatalf("expected one 201 and one 409, got %v", statuses)
	}
	assertDriverRows(t, pool, driverID, 1, 1)
}

func newTripHTTPFixture(t *testing.T) (*pgxpool.Pool, http.Handler, uuid.UUID) {
	t.Helper()
	pool, repository, txManager := newRepository(t)
	driverID := uuid.New()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
		defer cancel()
		if _, err := pool.Exec(ctx, "DELETE FROM trips WHERE driver_id = $1", driverID); err != nil {
			t.Errorf("clean up HTTP test trips: %v", err)
		}
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	meter := metricnoop.NewMeterProvider()
	metrics, err := telemetry.NewTripMetrics(meter, 0)
	if err != nil {
		t.Fatalf("create trip metrics: %v", err)
	}
	clock := httpTestClock{}
	server := router.NewServer(
		tripcreatehandler.NewHandler(tripcreate.New(repository, txManager, clock, httpTestIDs{}, logger, metrics)),
		tripgethandler.NewHandler(tripget.New(repository)),
		tripfinishhandler.NewHandler(tripfinish.New(repository, txManager, clock, logger, metrics)),
		positioncreatehandler.NewHandler(positioncreate.New(repository, txManager, clock)),
		positionlisthandler.NewHandler(positionlist.New(repository)),
		pool,
		integrationTimeout,
	)
	handler, err := router.New(server, logger, tracenoop.NewTracerProvider(), meter)
	if err != nil {
		t.Fatalf("create HTTP router: %v", err)
	}
	return pool, handler, driverID
}

func tripRequestBody(driverID uuid.UUID) string {
	return fmt.Sprintf(`{"driver_id":%q,"end_point":{"latitude":0,"longitude":-180},"price":1450,"start_point":{"latitude":59.25,"longitude":30.5},"user_id":"df21f78e-3521-43c2-9647-2b43fac77cd6"}`, driverID.String())
}

func tripHTTPRequest(handler http.Handler, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func assertHTTPStatus(t *testing.T, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	if response.Code != want {
		t.Fatalf("expected HTTP %d, got %d: %s", want, response.Code, response.Body.String())
	}
}

func assertDriverBusyProblem(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	assertHTTPStatus(t, response, http.StatusConflict)
	if contentType := response.Header().Get("Content-Type"); contentType != "application/problem+json" {
		t.Fatalf("expected problem+json, got %q", contentType)
	}
	var problem httpv1gen.Problem
	if err := json.Unmarshal(response.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode driver busy problem: %v", err)
	}
	if problem.Code != "driver_busy" || problem.Status != http.StatusConflict {
		t.Fatalf("unexpected problem: %+v", problem)
	}
}

func assertDriverRows(t *testing.T, pool *pgxpool.Pool, driverID uuid.UUID, wantTrips, wantHistory int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()
	var trips, history int
	if err := pool.QueryRow(ctx, `SELECT count(DISTINCT t.id), count(h.id)
		FROM trips t LEFT JOIN trip_status_history h ON h.trip_id = t.id
		WHERE t.driver_id = $1`, driverID).Scan(&trips, &history); err != nil {
		t.Fatalf("count driver trips and history: %v", err)
	}
	if trips != wantTrips || history != wantHistory {
		t.Fatalf("expected %d trips and %d history entries, got %d and %d", wantTrips, wantHistory, trips, history)
	}
}

type httpTestClock struct{}

func (httpTestClock) Now() time.Time { return time.Now().UTC() }

type httpTestIDs struct{}

func (httpTestIDs) New() uuid.UUID { return uuid.New() }
