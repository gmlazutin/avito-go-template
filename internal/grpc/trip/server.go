package trip

import (
	"github.com/gmlazutin/avito-go-template/internal/generated/trip/v1"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/addposition"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/create"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/finish"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/get"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/listpositions"
)

type Server struct {
	tripv1.UnsafeTripServiceServer
	create.Creator
	get.Getter
	finish.Finisher
	addposition.PositionAdder
	listpositions.PositionLister
}

var _ tripv1.TripServiceServer = (*Server)(nil)
