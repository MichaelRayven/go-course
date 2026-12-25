package tripcommands

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	createuc "github.com/MichaelRayven/go-course/internal/usecase/trip/create"
)

const (
	reasonEmpty           = "must not be empty"
	reasonInvalidJSON     = "invalid_json"
	reasonValidationError = "validation_error"
	reasonDriverBusy      = "driver_busy"
	reasonProcessingError = "processing_error"
)

type coordinatesDTO struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

type createTripCommandDTO struct {
	CommandID  string          `json:"command_id"`
	UserID     string          `json:"user_id"`
	DriverID   string          `json:"driver_id"`
	StartPoint *coordinatesDTO `json:"start_point"`
	EndPoint   *coordinatesDTO `json:"end_point"`
	Price      *int64          `json:"price"`
	IssuedAt   string          `json:"issued_at"`
}

type parsedCommand struct {
	CommandID uuid.UUID
	Input     createuc.Input
	IssuedAt  time.Time
}

func parseAndValidate(raw []byte) (parsedCommand, string, error) {
	var dto createTripCommandDTO
	if err := json.Unmarshal(raw, &dto); err != nil {
		return parsedCommand{}, reasonInvalidJSON, fmt.Errorf("unmarshal command JSON: %w", err)
	}

	commandID, err := parseRequiredUUID("command_id", dto.CommandID)
	if err != nil {
		return parsedCommand{}, reasonValidationError, err
	}
	userID, err := parseRequiredUUID("user_id", dto.UserID)
	if err != nil {
		return parsedCommand{}, reasonValidationError, err
	}
	driverID, err := parseRequiredUUID("driver_id", dto.DriverID)
	if err != nil {
		return parsedCommand{}, reasonValidationError, err
	}

	startPoint, err := parseCoordinates("start_point", dto.StartPoint)
	if err != nil {
		return parsedCommand{}, reasonValidationError, err
	}
	endPoint, err := parseCoordinates("end_point", dto.EndPoint)
	if err != nil {
		return parsedCommand{}, reasonValidationError, err
	}

	if dto.Price == nil {
		return parsedCommand{}, reasonValidationError, &trip.ValidationError{Field: "price", Reason: reasonEmpty}
	}
	if *dto.Price < 0 {
		return parsedCommand{}, reasonValidationError, &trip.ValidationError{Field: "price", Reason: "cannot be negative"}
	}

	if dto.IssuedAt == "" {
		return parsedCommand{}, reasonValidationError, &trip.ValidationError{Field: "issued_at", Reason: reasonEmpty}
	}
	issuedAt, err := time.Parse(time.RFC3339, dto.IssuedAt)
	if err != nil {
		return parsedCommand{}, reasonValidationError, &trip.ValidationError{Field: "issued_at", Reason: "must be RFC3339 timestamp"}
	}

	return parsedCommand{
		CommandID: commandID,
		Input: createuc.Input{
			UserID:     userID,
			DriverID:   driverID,
			StartPoint: startPoint,
			EndPoint:   endPoint,
			Price:      *dto.Price,
		},
		IssuedAt: issuedAt.UTC(),
	}, "", nil
}

func parseRequiredUUID(field, raw string) (uuid.UUID, error) {
	if raw == "" {
		return uuid.Nil, &trip.ValidationError{Field: field, Reason: reasonEmpty}
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, &trip.ValidationError{Field: field, Reason: "must be a valid UUID"}
	}
	return id, nil
}

func parseCoordinates(field string, dto *coordinatesDTO) (trip.Coordinates, error) {
	if dto == nil || dto.Latitude == nil || dto.Longitude == nil {
		return trip.Coordinates{}, &trip.ValidationError{Field: field, Reason: "must contain latitude and longitude"}
	}
	if *dto.Latitude < -90 || *dto.Latitude > 90 {
		return trip.Coordinates{}, &trip.ValidationError{Field: field + ".latitude", Reason: "must be between -90 and 90"}
	}
	if *dto.Longitude < -180 || *dto.Longitude > 180 {
		return trip.Coordinates{}, &trip.ValidationError{Field: field + ".longitude", Reason: "must be between -180 and 180"}
	}
	return trip.Coordinates{
		Latitude:  *dto.Latitude,
		Longitude: *dto.Longitude,
	}, nil
}
