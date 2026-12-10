package events_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	"github.com/MichaelRayven/go-course/internal/gateway/events"
)

type spyProducer struct {
	topic   string
	key     []byte
	value   []byte
	headers []kgo.RecordHeader
	err     error
}

func (s *spyProducer) Publish(_ context.Context, topic string, key, value []byte, headers []kgo.RecordHeader) error {
	s.topic = topic
	s.key = key
	s.value = value
	s.headers = headers
	return s.err
}

func headerMap(headers []kgo.RecordHeader) map[string]string {
	m := make(map[string]string, len(headers))
	for _, h := range headers {
		m[h.Key] = string(h.Value)
	}
	return m
}

func TestPublishTripCompleted(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	startedAt := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	finishedAt := time.Date(2026, 8, 24, 12, 18, 0, 0, time.UTC)
	occurredAt := time.Date(2026, 8, 24, 12, 18, 1, 0, time.UTC)

	spy := &spyProducer{}
	pub, err := events.NewPublisher(spy, "trip.events.v1", mp, func() time.Time { return occurredAt })
	if err != nil {
		t.Fatalf("NewPublisher: %v", err)
	}

	tr := trip.Trip{
		ID:         uuid.New(),
		UserID:     uuid.New(),
		DriverID:   uuid.New(),
		Price:      1450,
		Status:     trip.StatusCompleted,
		StartedAt:  startedAt,
		FinishedAt: &finishedAt,
	}

	if err := pub.PublishTripCompleted(context.Background(), tr); err != nil {
		t.Fatalf("PublishTripCompleted: %v", err)
	}

	if spy.topic != "trip.events.v1" {
		t.Errorf("topic = %q, want trip.events.v1", spy.topic)
	}
	if string(spy.key) != tr.ID.String() {
		t.Errorf("key = %q, want %q", string(spy.key), tr.ID.String())
	}

	var body map[string]any
	if err := json.Unmarshal(spy.value, &body); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}

	hdrs := headerMap(spy.headers)
	if hdrs["event_type"] != events.EventTypeCompleted {
		t.Errorf("header event_type = %q, want %q", hdrs["event_type"], events.EventTypeCompleted)
	}
	if hdrs["content-type"] != "application/json" {
		t.Errorf("header content-type = %q, want application/json", hdrs["content-type"])
	}
	if hdrs["event_id"] == "" || hdrs["event_id"] != body["event_id"] {
		t.Errorf("header event_id %q does not match body event_id %v", hdrs["event_id"], body["event_id"])
	}
	if _, err := uuid.Parse(hdrs["event_id"]); err != nil {
		t.Errorf("event_id is not a valid UUID: %v", err)
	}
	if body["trip_id"] != tr.ID.String() || body["user_id"] != tr.UserID.String() || body["driver_id"] != tr.DriverID.String() {
		t.Errorf("unexpected ids in payload: %+v", body)
	}
	if body["started_at"] != "2026-08-24T12:00:00Z" || body["finished_at"] != "2026-08-24T12:18:00Z" || body["occurred_at"] != "2026-08-24T12:18:01Z" {
		t.Errorf("unexpected timestamps in payload: %+v", body)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "tripgo.events.published" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("metric tripgo.events.published not recorded")
	}
}

func TestPublishTripCompletedError(t *testing.T) {
	spy := &spyProducer{err: errors.New("broker down")}
	pub, err := events.NewPublisher(spy, "trip.events.v1", nil, nil)
	if err != nil {
		t.Fatalf("NewPublisher: %v", err)
	}

	if err := pub.PublishTripCompleted(context.Background(), trip.Trip{ID: uuid.New()}); err == nil {
		t.Fatalf("expected error, got nil")
	}
}
