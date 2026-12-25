//go:generate go tool mockgen -source=${GOFILE} -destination=mocks_test.go -package=${GOPACKAGE}_test

package create

import (
	"context"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	createposuc "github.com/MichaelRayven/go-course/internal/usecase/trip/position/create"
)

type Usecase interface {
	Execute(ctx context.Context, input createposuc.Input) (*trip.Position, error)
}
