package create

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/gmlazutin/avito-go-template/internal/api/httpv1/gen"
)

const maxRequestBodySize = 1 << 20

func decodeRequest(w http.ResponseWriter, r *http.Request) (httpv1gen.CreateTripPositionJSONRequestBody, error) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return httpv1gen.CreateTripPositionJSONRequestBody{}, errors.New("Content-Type must be application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
	// Pointers distinguish required zero coordinates from missing or null values.
	var wire struct {
		Coordinates *struct {
			Latitude  *float64 `json:"latitude"`
			Longitude *float64 `json:"longitude"`
		} `json:"coordinates"`
		RecordedAt *time.Time `json:"recorded_at"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return httpv1gen.CreateTripPositionJSONRequestBody{}, errors.New("request body is invalid")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return httpv1gen.CreateTripPositionJSONRequestBody{}, errors.New("request body must contain a single JSON object")
	}
	if wire.Coordinates == nil || wire.Coordinates.Latitude == nil || wire.Coordinates.Longitude == nil || wire.RecordedAt == nil {
		return httpv1gen.CreateTripPositionJSONRequestBody{}, errors.New("request body is missing required fields")
	}
	return httpv1gen.CreateTripPositionJSONRequestBody{
		Coordinates: httpv1gen.Coordinates{Latitude: *wire.Coordinates.Latitude, Longitude: *wire.Coordinates.Longitude},
		RecordedAt:  *wire.RecordedAt,
	}, nil
}
