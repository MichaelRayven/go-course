package kafka_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/MichaelRayven/go-course/internal/infra/kafka"
)

type fakeSyncProducer struct {
	records []*kgo.Record
	err     error
}

func (f *fakeSyncProducer) ProduceSync(_ context.Context, rs ...*kgo.Record) kgo.ProduceResults {
	f.records = append(f.records, rs...)
	results := make(kgo.ProduceResults, 0, len(rs))
	for _, r := range rs {
		results = append(results, kgo.ProduceResult{Record: r, Err: f.err})
	}
	return results
}

func (f *fakeSyncProducer) Close() {}

func TestProducerPublishTracingAndMetrics(t *testing.T) {
	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExporter))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	prop := propagation.TraceContext{}
	fake := &fakeSyncProducer{}

	p, err := kafka.NewProducerWithClient(fake, time.Second, tp, mp, prop)
	if err != nil {
		t.Fatalf("NewProducerWithClient: %v", err)
	}
	defer p.Close()

	rootCtx, rootSpan := tp.Tracer("test").Start(context.Background(), "finish-trip")
	rootTraceID := rootSpan.SpanContext().TraceID()

	err = p.Publish(rootCtx, "trip.events.v1", []byte("trip-1"), []byte(`{"ok":true}`), []kgo.RecordHeader{
		{Key: "event_type", Value: []byte("trip.completed")},
	})
	rootSpan.End()
	if err != nil {
		t.Fatalf("Publish error: %v", err)
	}

	if len(fake.records) != 1 {
		t.Fatalf("expected 1 record, got %d", len(fake.records))
	}
	rec := fake.records[0]
	if rec.Topic != "trip.events.v1" || string(rec.Key) != "trip-1" {
		t.Fatalf("unexpected record topic/key: %s / %s", rec.Topic, string(rec.Key))
	}

	extracted := prop.Extract(context.Background(), kafka.HeaderCarrier{Headers: &rec.Headers})
	if gotTraceID := trace.SpanContextFromContext(extracted).TraceID(); gotTraceID != rootTraceID {
		t.Errorf("trace_id not propagated in Kafka headers: got %s, want %s", gotTraceID, rootTraceID)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "messaging.publish.duration" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("metric messaging.publish.duration not found")
	}
}

func TestProducerPublishError(t *testing.T) {
	fake := &fakeSyncProducer{err: errors.New("broker unavailable")}
	p, err := kafka.NewProducerWithClient(fake, time.Second, nil, nil, nil)
	if err != nil {
		t.Fatalf("NewProducerWithClient: %v", err)
	}

	if err := p.Publish(context.Background(), "trip.events.v1", nil, nil, nil); err == nil {
		t.Fatalf("expected error, got nil")
	}
}

type hangingSyncProducer struct{}

func (hangingSyncProducer) ProduceSync(ctx context.Context, rs ...*kgo.Record) kgo.ProduceResults {
	<-ctx.Done()
	results := make(kgo.ProduceResults, 0, len(rs))
	for _, r := range rs {
		results = append(results, kgo.ProduceResult{Record: r, Err: ctx.Err()})
	}
	return results
}

func (hangingSyncProducer) Close() {}

func TestProducerPublishTimesOutWhenBrokerHangs(t *testing.T) {
	p, err := kafka.NewProducerWithClient(hangingSyncProducer{}, 50*time.Millisecond, nil, nil, nil)
	if err != nil {
		t.Fatalf("NewProducerWithClient: %v", err)
	}

	start := time.Now()
	err = p.Publish(context.Background(), "trip.events.v1", []byte("k"), []byte("v"), nil)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("Publish took too long (%v) on hanging broker", elapsed)
	}
}
