package create

import (
	"time"

	"github.com/google/uuid"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	api "github.com/MichaelRayven/go-course/internal/generated"
	createuc "github.com/MichaelRayven/go-course/internal/usecase/trip/position/create"
)

type coordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

type request struct {
	Coordinates *coordinates `json:"coordinates"`
	RecordedAt  *time.Time   `json:"recorded_at"`
}

func (req request) toInput(tripID uuid.UUID) (createuc.Input, error) {
	coords, err := req.Coordinates.toDomain("coordinates")
	if err != nil {
		return createuc.Input{}, err
	}
	if req.RecordedAt == nil {
		return createuc.Input{}, missing("recorded_at")
	}

	return createuc.Input{
		TripID:      tripID,
		Coordinates: coords,
		RecordedAt:  *req.RecordedAt,
	}, nil
}

func (c *coordinates) toDomain(field string) (trip.Coordinates, error) {
	switch {
	case c == nil:
		return trip.Coordinates{}, missing(field)
	case c.Latitude == nil:
		return trip.Coordinates{}, missing(field + ".latitude")
	case c.Longitude == nil:
		return trip.Coordinates{}, missing(field + ".longitude")
	}

	return trip.Coordinates{
		Latitude:  *c.Latitude,
		Longitude: *c.Longitude,
	}, nil
}

func missing(field string) error {
	return &trip.ValidationError{Field: field, Reason: "is required"}
}

func toAPI(pos trip.Position) api.TripPosition {
	return api.TripPosition{
		Id:     pos.ID,
		TripId: pos.TripID,
		Coordinates: api.Coordinates{
			Latitude:  pos.Coordinates.Latitude,
			Longitude: pos.Coordinates.Longitude,
		},
		RecordedAt: pos.RecordedAt,
	}
}
