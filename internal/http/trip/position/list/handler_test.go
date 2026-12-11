package list_test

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
	positionlist "github.com/gmlazutin/avito-go-template/internal/http/trip/position/list"
)

func TestHandler(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	points := []domaintrip.Position{{ID: 2, TripID: id, RecordedAt: time.Now()}, {ID: 3, TripID: id, RecordedAt: time.Now()}}
	cases := []struct {
		name   string
		points []domaintrip.Position
		err    error
		status int
	}{
		{name: "route", points: points, status: 200},
		{name: "empty", status: 200},
		{name: "missing", err: domaintrip.ErrTripNotFound, status: 404},
		{name: "internal", err: errors.New("password=secret"), status: 500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			useCase := NewMockuseCase(gomock.NewController(t))
			useCase.EXPECT().Execute(gomock.Any(), id, domaintrip.PositionFilter{}).Return(tc.points, tc.err)
			recorder := httptest.NewRecorder()
			server := router.NewServer(nil, nil, nil, nil, positionlist.NewHandler(useCase), nil, time.Second)
			handler := httpv1gen.HandlerWithOptions(server, httpv1gen.ChiServerOptions{ErrorHandlerFunc: server.OpenAPIError})
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/trips/"+id.String()+"/positions", nil))
			if recorder.Code != tc.status || strings.Contains(recorder.Body.String(), "secret") {
				t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
			}
			if tc.err != nil {
				return
			}
			var result httpv1gen.TripPositionsResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Positions == nil || len(result.Positions) != len(tc.points) {
				t.Fatalf("unexpected route: %s", recorder.Body.String())
			}
			for i, point := range tc.points {
				if result.Positions[i].Id != point.ID || result.Positions[i].TripId != id {
					t.Fatalf("unexpected point: %+v", result.Positions[i])
				}
			}
		})
	}
}
