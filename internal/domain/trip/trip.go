package trip

import (
	"math"
	"time"

	"github.com/google/uuid"
)

type Coordinates struct {
	Latitude  float64
	Longitude float64
}

type Status string

const (
	StatusActive    Status = "active"
	StatusCompleted Status = "completed"
)

type Trip struct {
	ID             uuid.UUID
	UserID         uuid.UUID
	DriverID       uuid.UUID
	StartPoint     Coordinates
	EndPoint       Coordinates
	Price          int64
	Status         Status
	StartedAt      time.Time
	FinishedAt     *time.Time
	LastPositionAt *time.Time
}

const (
	reasonEmpty    = "must not be empty"
	reasonLatRange = "must be between -90 and 90 degrees"
	reasonLonRange = "must be between -180 and 180 degrees"
)

func New(id, userID, driverID uuid.UUID, startPoint, endPoint Coordinates, price int64, startedAt time.Time) (*Trip, error) {
	if id == uuid.Nil {
		return nil, &ValidationError{Field: "ID", Reason: reasonEmpty}
	}
	if userID == uuid.Nil {
		return nil, &ValidationError{Field: "UserID", Reason: reasonEmpty}
	}
	if driverID == uuid.Nil {
		return nil, &ValidationError{Field: "DriverID", Reason: reasonEmpty}
	}
	if err := validateCoordinates("EndPoint", endPoint); err != nil {
		return nil, err
	}
	if err := validateCoordinates("StartPoint", startPoint); err != nil {
		return nil, err
	}
	if price < 0 {
		return nil, &ValidationError{Field: "Price", Reason: "cannot be negative"}
	}

	return &Trip{
		ID:             id,
		UserID:         userID,
		DriverID:       driverID,
		StartPoint:     startPoint,
		EndPoint:       endPoint,
		Price:          price,
		Status:         StatusActive,
		StartedAt:      startedAt,
		FinishedAt:     nil,
		LastPositionAt: nil,
	}, nil
}

func validateCoordinates(prefix string, c Coordinates) error {
	if math.IsNaN(c.Latitude) || c.Latitude < -90 || c.Latitude > 90 {
		return &ValidationError{Field: prefix + ".Latitude", Reason: reasonLatRange}
	}
	if math.IsNaN(c.Longitude) || c.Longitude < -180 || c.Longitude > 180 {
		return &ValidationError{Field: prefix + ".Longitude", Reason: reasonLonRange}
	}
	return nil
}

func (t *Trip) Finish(at time.Time) error {
	if t.Status != StatusActive {
		return ErrTripCompleted
	}
	if t.StartedAt.After(at) {
		return ErrFinishBeforeStart
	}

	t.Status = StatusCompleted
	t.FinishedAt = &at
	return nil
}

func (t *Trip) CanAcceptPositions() error {
	if t.Status != StatusActive {
		return ErrTripCompleted
	}
	return nil
}
