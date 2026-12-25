package create

import (
	"context"

	tripv1 "github.com/MichaelRayven/go-course/internal/generated/trip/v1"
	"github.com/MichaelRayven/go-course/internal/grpc/domainerror"
	"github.com/MichaelRayven/go-course/internal/grpc/trip/convert"
	createposuc "github.com/MichaelRayven/go-course/internal/usecase/trip/position/create"
)

type Handler struct {
	uc Usecase
}

func New(uc Usecase) *Handler {
	return &Handler{uc: uc}
}

func (h *Handler) Handle(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	tripID, err := convert.ParseUUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	coords, err := convert.CoordinatesFromProto("coordinates", req.GetCoordinates())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	recordedAt, err := convert.TimestampFromProto("recorded_at", req.GetRecordedAt())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	pos, err := h.uc.Execute(ctx, createposuc.Input{
		TripID:      tripID,
		Coordinates: coords,
		RecordedAt:  recordedAt,
	})
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	return convert.PositionToProto(pos), nil
}
