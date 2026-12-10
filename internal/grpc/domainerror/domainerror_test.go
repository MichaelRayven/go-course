package domainerror_test

import (
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	"github.com/MichaelRayven/go-course/internal/grpc/domainerror"
)

func TestToStatus(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode codes.Code
	}{
		{
			name:     "nil error",
			err:      nil,
			wantCode: codes.OK,
		},
		{
			name:     "validation error",
			err:      fmt.Errorf("wrap: %w", &trip.ValidationError{Field: "price", Reason: "cannot be negative"}),
			wantCode: codes.InvalidArgument,
		},
		{
			name:     "trip not found",
			err:      fmt.Errorf("fetch: %w", trip.ErrTripNotFound),
			wantCode: codes.NotFound,
		},
		{
			name:     "trip completed",
			err:      fmt.Errorf("finish: %w", trip.ErrTripCompleted),
			wantCode: codes.FailedPrecondition,
		},
		{
			name:     "driver busy",
			err:      fmt.Errorf("save: %w", trip.ErrDriverBusy),
			wantCode: codes.AlreadyExists,
		},
		{
			name:     "finish before start maps to internal",
			err:      trip.ErrFinishBeforeStart,
			wantCode: codes.Internal,
		},
		{
			name:     "unknown error maps to internal",
			err:      errors.New("pgx: connection reset"),
			wantCode: codes.Internal,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := domainerror.ToStatus(tt.err)
			if tt.err == nil {
				if got != nil {
					t.Fatalf("expected nil, got %v", got)
				}
				return
			}

			st, ok := status.FromError(got)
			if !ok {
				t.Fatalf("expected gRPC status error, got %T: %v", got, got)
			}
			if st.Code() != tt.wantCode {
				t.Errorf("expected code %s, got %s (msg=%q)", tt.wantCode, st.Code(), st.Message())
			}
			if tt.wantCode == codes.Internal && st.Message() == tt.err.Error() {
				t.Errorf("internal error leaked raw message: %q", st.Message())
			}
		})
	}
}
