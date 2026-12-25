package create

import (
	"context"

	tripv1 "github.com/MichaelRayven/go-course/internal/generated/trip/v1"
	"github.com/MichaelRayven/go-course/internal/grpc/domainerror"
	"github.com/MichaelRayven/go-course/internal/grpc/trip/convert"
	createuc "github.com/MichaelRayven/go-course/internal/usecase/trip/create"
)

type Handler struct {
	uc Usecase
}

func New(uc Usecase) *Handler {
	return &Handler{uc: uc}
}

func (h *Handler) Handle(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	userID, err := convert.ParseUUID("user_id", req.GetUserId())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	driverID, err := convert.ParseUUID("driver_id", req.GetDriverId())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	startPoint, err := convert.CoordinatesFromProto("start_point", req.GetStartPoint())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	endPoint, err := convert.CoordinatesFromProto("end_point", req.GetEndPoint())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	t, err := h.uc.Execute(ctx, createuc.Input{
		UserID:     userID,
		DriverID:   driverID,
		StartPoint: startPoint,
		EndPoint:   endPoint,
		Price:      req.GetPrice(),
	})
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	return convert.TripToProto(t), nil
}
