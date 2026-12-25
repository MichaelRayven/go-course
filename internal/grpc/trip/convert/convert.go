package convert

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	tripv1 "github.com/MichaelRayven/go-course/internal/generated/trip/v1"
)

const reasonEmpty = "must not be empty"

func ParseUUID(field, raw string) (uuid.UUID, error) {
	if raw == "" {
		return uuid.Nil, &trip.ValidationError{Field: field, Reason: reasonEmpty}
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, &trip.ValidationError{Field: field, Reason: "must be a valid UUID"}
	}
	return id, nil
}

func CoordinatesFromProto(field string, pb *tripv1.Coordinates) (trip.Coordinates, error) {
	if pb == nil {
		return trip.Coordinates{}, &trip.ValidationError{Field: field, Reason: reasonEmpty}
	}
	return trip.Coordinates{
		Latitude:  pb.GetLatitude(),
		Longitude: pb.GetLongitude(),
	}, nil
}

func CoordinatesToProto(c trip.Coordinates) *tripv1.Coordinates {
	return &tripv1.Coordinates{
		Latitude:  c.Latitude,
		Longitude: c.Longitude,
	}
}

func TimestampFromProto(field string, ts *timestamppb.Timestamp) (time.Time, error) {
	if ts == nil {
		return time.Time{}, &trip.ValidationError{Field: field, Reason: reasonEmpty}
	}
	if err := ts.CheckValid(); err != nil {
		return time.Time{}, &trip.ValidationError{Field: field, Reason: "must be a valid timestamp"}
	}
	return ts.AsTime().UTC(), nil
}

func OptionalTimestampFromProto(field string, ts *timestamppb.Timestamp) (*time.Time, error) {
	if ts == nil {
		return nil, nil
	}
	if err := ts.CheckValid(); err != nil {
		return nil, &trip.ValidationError{Field: field, Reason: "must be a valid timestamp"}
	}
	t := ts.AsTime().UTC()
	return &t, nil
}

func TimestampToProto(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t.UTC())
}

func OptionalTimestampToProto(t *time.Time) *timestamppb.Timestamp {
	if t == nil || t.IsZero() {
		return nil
	}
	return timestamppb.New(t.UTC())
}

func StatusToProto(s trip.Status) tripv1.TripStatus {
	switch s {
	case trip.StatusActive:
		return tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case trip.StatusCompleted:
		return tripv1.TripStatus_TRIP_STATUS_COMPLETED
	default:
		return tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	}
}

func StatusFromProto(s tripv1.TripStatus) (trip.Status, error) {
	switch s {
	case tripv1.TripStatus_TRIP_STATUS_ACTIVE:
		return trip.StatusActive, nil
	case tripv1.TripStatus_TRIP_STATUS_COMPLETED:
		return trip.StatusCompleted, nil
	default:
		return "", &trip.ValidationError{Field: "status", Reason: "must be specified"}
	}
}

func TripToProto(t *trip.Trip) *tripv1.Trip {
	if t == nil {
		return nil
	}

	return &tripv1.Trip{
		Id:             t.ID.String(),
		UserId:         t.UserID.String(),
		DriverId:       t.DriverID.String(),
		StartPoint:     CoordinatesToProto(t.StartPoint),
		EndPoint:       CoordinatesToProto(t.EndPoint),
		Price:          t.Price,
		Status:         StatusToProto(t.Status),
		StartedAt:      TimestampToProto(t.StartedAt),
		FinishedAt:     OptionalTimestampToProto(t.FinishedAt),
		LastPositionAt: OptionalTimestampToProto(t.LastPositionAt),
	}
}

func PositionToProto(p *trip.Position) *tripv1.Position {
	if p == nil {
		return nil
	}

	return &tripv1.Position{
		Id:          p.ID,
		TripId:      p.TripID.String(),
		Coordinates: CoordinatesToProto(p.Coordinates),
		RecordedAt:  TimestampToProto(p.RecordedAt),
	}
}

func PositionsToProto(positions []trip.Position) []*tripv1.Position {
	out := make([]*tripv1.Position, 0, len(positions))
	for i := range positions {
		out = append(out, PositionToProto(&positions[i]))
	}
	return out
}
