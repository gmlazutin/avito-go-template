package position

import (
	"github.com/gmlazutin/avito-go-template/internal/api/httpv1/gen"
	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
)

func Response(point domaintrip.Position) httpv1gen.TripPosition {
	return httpv1gen.TripPosition{Id: point.ID, TripId: point.TripID, Coordinates: httpv1gen.Coordinates(point.Coordinates), RecordedAt: point.RecordedAt}
}
