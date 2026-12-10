package list

import (
	"net/http"

	"github.com/gmlazutin/avito-go-template/internal/api/httpv1/gen"
	domaintrip "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/http/domainerror"
	"github.com/gmlazutin/avito-go-template/internal/http/response"
	"github.com/gmlazutin/avito-go-template/internal/http/trip/position"
)

type Handler struct{ useCase useCase }

func NewHandler(useCase useCase) *Handler { return &Handler{useCase: useCase} }
func (h *Handler) Handle(w http.ResponseWriter, r *http.Request, id httpv1gen.TripId) {
	points, err := h.useCase.Execute(r.Context(), id, domaintrip.PositionFilter{})
	if err != nil {
		domainerror.Write(w, r, err)
		return
	}
	result := httpv1gen.TripPositionsResponse{Positions: make([]httpv1gen.TripPosition, 0, len(points))}
	for _, point := range points {
		result.Positions = append(result.Positions, position.Response(point))
	}
	if err := response.JSON(w, http.StatusOK, result); err != nil {
		domainerror.Write(w, r, err)
	}
}
