package events

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
)

const (
	meterScope         = "github.com/MichaelRayven/go-course/internal/gateway/events"
	EventTypeCompleted = "trip.completed"
	contentTypeJSON    = "application/json"
)

type messageProducer interface {
	Publish(ctx context.Context, topic string, key, value []byte, headers []kgo.RecordHeader) error
}

type tripCompletedEvent struct {
	EventID    string `json:"event_id"`
	EventType  string `json:"event_type"`
	TripID     string `json:"trip_id"`
	UserID     string `json:"user_id"`
	DriverID   string `json:"driver_id"`
	Price      int64  `json:"price"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
	OccurredAt string `json:"occurred_at"`
}

// Publisher serializes domain events to JSON and publishes them via Kafka.
type Publisher struct {
	producer  messageProducer
	topic     string
	published metric.Int64Counter
	now       func() time.Time
}

func NewPublisher(
	producer messageProducer,
	topic string,
	mp metric.MeterProvider,
	now func() time.Time,
) (*Publisher, error) {
	if mp == nil {
		mp = noopmetric.NewMeterProvider()
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}

	counter, err := mp.Meter(meterScope).Int64Counter(
		"tripgo.events.published",
		metric.WithUnit("{event}"),
		metric.WithDescription("Number of published domain events."),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.events.published counter: %w", err)
	}

	return &Publisher{
		producer:  producer,
		topic:     topic,
		published: counter,
		now:       now,
	}, nil
}

func (p *Publisher) PublishTripCompleted(ctx context.Context, t trip.Trip) error {
	eventID := uuid.NewString()
	occurredAt := p.now().UTC()

	finishedAt := occurredAt
	if t.FinishedAt != nil && !t.FinishedAt.IsZero() {
		finishedAt = t.FinishedAt.UTC()
	}

	payload := tripCompletedEvent{
		EventID:    eventID,
		EventType:  EventTypeCompleted,
		TripID:     t.ID.String(),
		UserID:     t.UserID.String(),
		DriverID:   t.DriverID.String(),
		Price:      t.Price,
		StartedAt:  t.StartedAt.UTC().Format(time.RFC3339),
		FinishedAt: finishedAt.Format(time.RFC3339),
		OccurredAt: occurredAt.Format(time.RFC3339),
	}

	body, err := json.Marshal(payload)
	if err != nil {
		p.recordPublished(ctx, "error")
		return fmt.Errorf("marshal trip completed event: %w", err)
	}

	headers := []kgo.RecordHeader{
		{Key: "event_type", Value: []byte(EventTypeCompleted)},
		{Key: "event_id", Value: []byte(eventID)},
		{Key: "content-type", Value: []byte(contentTypeJSON)},
	}

	if err := p.producer.Publish(ctx, p.topic, []byte(t.ID.String()), body, headers); err != nil {
		p.recordPublished(ctx, "error")
		return fmt.Errorf("publish trip completed event: %w", err)
	}

	p.recordPublished(ctx, "ok")
	return nil
}

func (p *Publisher) recordPublished(ctx context.Context, result string) {
	p.published.Add(ctx, 1, metric.WithAttributes(
		attribute.String("event_type", EventTypeCompleted),
		attribute.String("result", result),
	))
}
