package wire

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/generated/trip/v1"
)

func ID(field, value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, &domain.ValidationError{Field: field, Reason: "must be a non-empty UUID"}
	}
	return id, nil
}

func Coordinates(field string, value *tripv1.Coordinates) (domain.Coordinates, error) {
	if value == nil {
		return domain.Coordinates{}, &domain.ValidationError{Field: field, Reason: "is required"}
	}
	return domain.Coordinates{Latitude: value.GetLatitude(), Longitude: value.GetLongitude()}, nil
}

func Timestamp(field string, value *timestamppb.Timestamp) (time.Time, error) {
	if err := value.CheckValid(); err != nil {
		return time.Time{}, &domain.ValidationError{Field: field, Reason: "must be a valid timestamp"}
	}
	return value.AsTime(), nil
}

func NewTrip(req *tripv1.CreateTripRequest) (domain.NewTrip, error) {
	user, err := ID("user_id", req.GetUserId())
	if err != nil {
		return domain.NewTrip{}, err
	}
	driver, err := ID("driver_id", req.GetDriverId())
	if err != nil {
		return domain.NewTrip{}, err
	}
	start, err := Coordinates("start_point", req.GetStartPoint())
	if err != nil {
		return domain.NewTrip{}, err
	}
	end, err := Coordinates("end_point", req.GetEndPoint())
	if err != nil {
		return domain.NewTrip{}, err
	}
	return domain.NewTrip{UserID: user, DriverID: driver, StartPoint: start, EndPoint: end, Price: req.GetPrice()}, nil
}

func PositionFilter(req *tripv1.ListPositionsRequest) (domain.PositionFilter, error) {
	var filter domain.PositionFilter
	if from := req.GetFrom(); from != nil {
		value, err := Timestamp("from", from)
		if err != nil {
			return filter, err
		}
		filter.From = &value
	}
	if to := req.GetTo(); to != nil {
		value, err := Timestamp("to", to)
		if err != nil {
			return filter, err
		}
		filter.To = &value
	}
	limit := req.GetLimit()
	if limit < 0 {
		return filter, &domain.ValidationError{Field: "limit", Reason: "must be non-negative"}
	}
	filter.Limit = uint64(limit)
	return filter, nil
}

func Trip(value domain.Trip) *tripv1.Trip {
	s := value.State()
	code := tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch s.Status {
	case domain.StatusActive:
		code = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case domain.StatusCompleted:
		code = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}
	result := &tripv1.Trip{
		Id: s.ID.String(), UserId: s.UserID.String(), DriverId: s.DriverID.String(),
		StartPoint: coordinates(s.StartPoint), EndPoint: coordinates(s.EndPoint), Price: s.Price, Status: code,
		StartedAt: timestamp(s.StartedAt),
	}
	if s.FinishedAt != nil {
		result.FinishedAt = timestamp(*s.FinishedAt)
	}
	if s.LastPositionAt != nil {
		result.LastPositionAt = timestamp(*s.LastPositionAt)
	}
	return result
}

func Position(value domain.Position) *tripv1.Position {
	return &tripv1.Position{Id: value.ID, TripId: value.TripID.String(), Coordinates: coordinates(value.Coordinates), RecordedAt: timestamp(value.RecordedAt)}
}

func coordinates(value domain.Coordinates) *tripv1.Coordinates {
	return &tripv1.Coordinates{Latitude: value.Latitude, Longitude: value.Longitude}
}

func timestamp(value time.Time) *timestamppb.Timestamp {
	if value.IsZero() {
		return nil
	}
	return timestamppb.New(value)
}
