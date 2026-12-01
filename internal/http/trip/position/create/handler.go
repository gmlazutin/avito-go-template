package create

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
	request, err := decodeRequest(w, r)
	if err != nil {
		domainerror.Write(w, r, domainerror.InvalidRequest(err))
		return
	}
	point, err := h.useCase.Execute(r.Context(), id, domaintrip.Coordinates(request.Coordinates), request.RecordedAt)
	if err != nil {
		domainerror.Write(w, r, err)
		return
	}
	if err := response.JSON(w, http.StatusCreated, position.Response(point)); err != nil {
		domainerror.Write(w, r, err)
	}
}
