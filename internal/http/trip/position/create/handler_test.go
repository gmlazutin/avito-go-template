package create_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/gmlazutin/avito-go-template/internal/api/httpv1/gen"
	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/http/router"
	positioncreate "github.com/gmlazutin/avito-go-template/internal/http/trip/position/create"
)

const validBody = `{"coordinates":{"latitude":0,"longitude":0},"recorded_at":"2026-12-01T12:00:00Z"}`

func TestHandlerSuccess(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	recordedAt := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	point := domaintrip.Position{ID: 42, TripID: id, RecordedAt: recordedAt}
	useCase := NewMockuseCase(gomock.NewController(t))
	useCase.EXPECT().Execute(gomock.Any(), id, domaintrip.Coordinates{}, recordedAt).Return(point, nil)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/trips/"+id.String()+"/positions", strings.NewReader(validBody))
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	server := router.NewServer(nil, nil, nil, positioncreate.NewHandler(useCase), nil, nil, time.Second)
	httpv1gen.HandlerWithOptions(server, httpv1gen.ChiServerOptions{ErrorHandlerFunc: server.OpenAPIError}).ServeHTTP(recorder, request)
	var wire struct {
		ID         int64     `json:"id"`
		TripID     uuid.UUID `json:"trip_id"`
		RecordedAt time.Time `json:"recorded_at"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusCreated || wire.ID != point.ID || wire.TripID != id || !wire.RecordedAt.Equal(recordedAt) {
		t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestInvalidTripID(t *testing.T) {
	t.Parallel()
	server := router.NewServer(nil, nil, nil, nil, nil, nil, time.Second)
	handler := httpv1gen.HandlerWithOptions(server, httpv1gen.ChiServerOptions{ErrorHandlerFunc: server.OpenAPIError})
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(method, "/api/v1/trips/invalid/positions", nil))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("invalid UUID returned %d", recorder.Code)
		}
	}
}

func TestHandlerErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body, content string
		err                 error
		status              int
	}{
		{name: "invalid JSON", body: `{`, status: 400},
		{name: "missing coordinates", body: `{"recorded_at":"2026-12-01T12:00:00Z"}`, status: 400},
		{name: "null coordinates", body: `{"coordinates":null,"recorded_at":"2026-12-01T12:00:00Z"}`, status: 400},
		{name: "missing latitude", body: `{"coordinates":{"longitude":0},"recorded_at":"2026-12-01T12:00:00Z"}`, status: 400},
		{name: "null longitude", body: `{"coordinates":{"latitude":0,"longitude":null},"recorded_at":"2026-12-01T12:00:00Z"}`, status: 400},
		{name: "missing time", body: `{"coordinates":{"latitude":0,"longitude":0}}`, status: 400},
		{name: "invalid time", body: `{"coordinates":{"latitude":0,"longitude":0},"recorded_at":"today"}`, status: 400},
		{name: "unknown field", body: strings.TrimSuffix(validBody, "}") + `,"extra":1}`, status: 400},
		{name: "trailing object", body: validBody + ` {}`, status: 400},
		{name: "oversized", body: strings.Repeat(" ", 1<<20) + validBody, status: 400},
		{name: "content type", body: validBody, content: "text/plain", status: 400},
		{name: "validation", err: &domaintrip.ValidationError{Field: "coordinates.latitude", Reason: "out of range"}, status: 400},
		{name: "not found", err: domaintrip.ErrTripNotFound, status: 404},
		{name: "completed", err: domaintrip.ErrTripCompleted, status: 409},
		{name: "internal", err: errors.New("password=secret"), status: 500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			useCase := NewMockuseCase(gomock.NewController(t))
			body := tc.body
			if tc.err != nil {
				body = validBody
				useCase.EXPECT().Execute(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(domaintrip.Position{}, tc.err)
			}
			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			content := tc.content
			if content == "" {
				content = "application/json"
			}
			request.Header.Set("Content-Type", content)
			recorder := httptest.NewRecorder()
			positioncreate.NewHandler(useCase).Handle(recorder, request, uuid.New())
			if recorder.Code != tc.status || strings.Contains(recorder.Body.String(), "secret") {
				t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}
