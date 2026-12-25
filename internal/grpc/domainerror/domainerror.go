package domainerror

import (
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
)

// ToStatus maps domain errors to gRPC status errors according to the service contract.
// Unknown or internal errors are hidden behind codes.Internal.
func ToStatus(err error) error {
	if err == nil {
		return nil
	}

	var vErr *trip.ValidationError
	if errors.As(err, &vErr) {
		return status.Error(codes.InvalidArgument, vErr.Error())
	}

	if errors.Is(err, trip.ErrTripNotFound) {
		return status.Error(codes.NotFound, "trip not found")
	}

	if errors.Is(err, trip.ErrTripCompleted) {
		return status.Error(codes.FailedPrecondition, "trip already completed")
	}

	if errors.Is(err, trip.ErrDriverBusy) {
		return status.Error(codes.AlreadyExists, "driver already has an active trip")
	}

	return status.Error(codes.Internal, "internal server error")
}
