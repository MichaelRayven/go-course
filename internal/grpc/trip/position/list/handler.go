package list

import (
	"context"
	"time"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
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

func (h *Handler) Handle(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	tripID, err := convert.ParseUUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	from, err := convert.OptionalTimestampFromProto("from", req.GetFrom())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	to, err := convert.OptionalTimestampFromProto("to", req.GetTo())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	if from != nil && to != nil && from.After(*to) {
		return nil, domainerror.ToStatus(&trip.ValidationError{Field: "from", Reason: "must not be after to"})
	}

	limit := int(req.GetLimit())
	if limit < 0 {
		return nil, domainerror.ToStatus(&trip.ValidationError{Field: "limit", Reason: "must not be negative"})
	}

	positions, err := h.uc.Execute(ctx, tripID)
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}

	filtered := filterPositions(positions, from, to, limit)
	return &tripv1.ListPositionsResponse{
		Positions: convert.PositionsToProto(filtered),
	}, nil
}

func filterPositions(positions []trip.Position, from, to *time.Time, limit int) []trip.Position {
	if from == nil && to == nil && limit == 0 {
		return positions
	}

	out := make([]trip.Position, 0, len(positions))
	for _, p := range positions {
		if from != nil && p.RecordedAt.Before(*from) {
			continue
		}
		if to != nil && p.RecordedAt.After(*to) {
			continue
		}
		out = append(out, p)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}
