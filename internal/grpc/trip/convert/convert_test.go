package convert_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	tripv1 "github.com/MichaelRayven/go-course/internal/generated/trip/v1"
	"github.com/MichaelRayven/go-course/internal/grpc/trip/convert"
)

func TestTripToProto(t *testing.T) {
	if got := convert.TripToProto(nil); got != nil {
		t.Fatalf("expected nil for nil trip, got %v", got)
	}

	startedAt := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	finishedAt := startedAt.Add(18 * time.Minute)
	lastPosAt := startedAt.Add(10 * time.Minute)

	tr := &trip.Trip{
		ID:             uuid.New(),
		UserID:         uuid.New(),
		DriverID:       uuid.New(),
		StartPoint:     trip.Coordinates{Latitude: 59.9398, Longitude: 30.3146},
		EndPoint:       trip.Coordinates{Latitude: 59.9290, Longitude: 30.3626},
		Price:          1450,
		Status:         trip.StatusCompleted,
		StartedAt:      startedAt,
		FinishedAt:     &finishedAt,
		LastPositionAt: &lastPosAt,
	}

	pb := convert.TripToProto(tr)
	if pb.GetId() != tr.ID.String() || pb.GetUserId() != tr.UserID.String() || pb.GetDriverId() != tr.DriverID.String() {
		t.Fatalf("UUID mismatch: got %+v", pb)
	}
	if pb.GetPrice() != 1450 || pb.GetStatus() != tripv1.TripStatus_TRIP_STATUS_COMPLETED {
		t.Fatalf("unexpected price/status: %d / %v", pb.GetPrice(), pb.GetStatus())
	}
	if !pb.GetStartedAt().AsTime().Equal(startedAt) {
		t.Errorf("started_at mismatch: got %v, want %v", pb.GetStartedAt().AsTime(), startedAt)
	}
	if !pb.GetFinishedAt().AsTime().Equal(finishedAt) {
		t.Errorf("finished_at mismatch: got %v, want %v", pb.GetFinishedAt().AsTime(), finishedAt)
	}
	if !pb.GetLastPositionAt().AsTime().Equal(lastPosAt) {
		t.Errorf("last_position_at mismatch: got %v, want %v", pb.GetLastPositionAt().AsTime(), lastPosAt)
	}
}

func TestTripToProtoZeroAndNilTimes(t *testing.T) {
	zero := time.Time{}
	tr := &trip.Trip{
		ID:             uuid.New(),
		UserID:         uuid.New(),
		DriverID:       uuid.New(),
		Status:         trip.StatusActive,
		StartedAt:      zero,
		FinishedAt:     nil,
		LastPositionAt: &zero,
	}

	pb := convert.TripToProto(tr)
	if pb.GetStartedAt() != nil {
		t.Errorf("expected nil StartedAt for zero time, got %v", pb.GetStartedAt())
	}
	if pb.GetFinishedAt() != nil {
		t.Errorf("expected nil FinishedAt for nil pointer, got %v", pb.GetFinishedAt())
	}
	if pb.GetLastPositionAt() != nil {
		t.Errorf("expected nil LastPositionAt for zero pointer, got %v", pb.GetLastPositionAt())
	}
	if pb.GetStatus() != tripv1.TripStatus_TRIP_STATUS_ACTIVE {
		t.Errorf("expected ACTIVE status, got %v", pb.GetStatus())
	}
}

func TestPositionToProto(t *testing.T) {
	if got := convert.PositionToProto(nil); got != nil {
		t.Fatalf("expected nil for nil position, got %v", got)
	}

	recAt := time.Date(2026, 8, 24, 12, 5, 0, 0, time.UTC)
	pos := &trip.Position{
		ID:          42,
		TripID:      uuid.New(),
		Coordinates: trip.Coordinates{Latitude: 59.93, Longitude: 30.31},
		RecordedAt:  recAt,
	}

	pb := convert.PositionToProto(pos)
	if pb.GetId() != 42 || pb.GetTripId() != pos.TripID.String() {
		t.Fatalf("unexpected position id/trip_id: %+v", pb)
	}
	if pb.GetCoordinates().GetLatitude() != 59.93 || pb.GetCoordinates().GetLongitude() != 30.31 {
		t.Fatalf("unexpected coordinates: %+v", pb.GetCoordinates())
	}
	if !pb.GetRecordedAt().AsTime().Equal(recAt) {
		t.Errorf("recorded_at mismatch: got %v, want %v", pb.GetRecordedAt().AsTime(), recAt)
	}
}

func TestFromProtoHelpers(t *testing.T) {
	var vErr *trip.ValidationError

	if _, err := convert.ParseUUID("trip_id", ""); !errors.As(err, &vErr) {
		t.Errorf("expected ValidationError for empty UUID, got %v", err)
	}
	if _, err := convert.ParseUUID("trip_id", "not-a-uuid"); !errors.As(err, &vErr) {
		t.Errorf("expected ValidationError for invalid UUID, got %v", err)
	}

	id := uuid.New()
	gotID, err := convert.ParseUUID("trip_id", id.String())
	if err != nil || gotID != id {
		t.Fatalf("ParseUUID failed: got %v, err %v", gotID, err)
	}

	if _, err := convert.CoordinatesFromProto("start_point", nil); !errors.As(err, &vErr) {
		t.Errorf("expected ValidationError for nil coordinates, got %v", err)
	}
	coords, err := convert.CoordinatesFromProto("start_point", &tripv1.Coordinates{Latitude: 1.5, Longitude: 2.5})
	if err != nil || coords.Latitude != 1.5 || coords.Longitude != 2.5 {
		t.Fatalf("CoordinatesFromProto failed: got %+v, err %v", coords, err)
	}

	if _, err := convert.TimestampFromProto("recorded_at", nil); !errors.As(err, &vErr) {
		t.Errorf("expected ValidationError for nil timestamp, got %v", err)
	}
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	gotTime, err := convert.TimestampFromProto("recorded_at", timestamppb.New(now))
	if err != nil || !gotTime.Equal(now) {
		t.Fatalf("TimestampFromProto failed: got %v, err %v", gotTime, err)
	}

	optNil, err := convert.OptionalTimestampFromProto("from", nil)
	if err != nil || optNil != nil {
		t.Fatalf("OptionalTimestampFromProto(nil) = %v, %v; want nil, nil", optNil, err)
	}
	optVal, err := convert.OptionalTimestampFromProto("from", timestamppb.New(now))
	if err != nil || optVal == nil || !optVal.Equal(now) {
		t.Fatalf("OptionalTimestampFromProto(now) = %v, %v", optVal, err)
	}

	if _, err := convert.StatusFromProto(tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED); !errors.As(err, &vErr) {
		t.Errorf("expected ValidationError for UNSPECIFIED status, got %v", err)
	}
	st, err := convert.StatusFromProto(tripv1.TripStatus_TRIP_STATUS_ACTIVE)
	if err != nil || st != trip.StatusActive {
		t.Fatalf("StatusFromProto(ACTIVE) = %v, %v", st, err)
	}
}
