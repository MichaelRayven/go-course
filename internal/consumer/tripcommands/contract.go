//go:generate go tool mockgen -source=${GOFILE} -destination=mocks_test.go -package=${GOPACKAGE}_test

package tripcommands

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	createuc "github.com/MichaelRayven/go-course/internal/usecase/trip/create"
)

type tripCreator interface {
	Execute(ctx context.Context, input createuc.Input) (*trip.Trip, error)
}

type commandInbox interface {
	Exists(ctx context.Context, commandID uuid.UUID) (bool, error)
	MarkProcessed(ctx context.Context, commandID, tripID uuid.UUID, processedAt time.Time) (bool, error)
}

type txManager interface {
	Do(ctx context.Context, fn func(ctx context.Context) error) error
}

type dlqPublisher interface {
	Publish(ctx context.Context, topic string, key, value []byte, headers []kgo.RecordHeader) error
}
