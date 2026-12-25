package finish

import (
	"context"

	tripv1 "github.com/MichaelRayven/go-course/internal/generated/trip/v1"
	"github.com/MichaelRayven/go-course/internal/grpc/domainerror"
	"github.com/MichaelRayven/go-course/internal/grpc/trip/convert"
)

type Handler struct {
	uc Usecase
}

func New(uc Usecase) *Handler {
	return &Handler{uc: uc}
}

func (h *Handler) Handle(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	tripID, err := convert.ParseUUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	t, err := h.uc.Execute(ctx, tripID)
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	return convert.TripToProto(t), nil
}
