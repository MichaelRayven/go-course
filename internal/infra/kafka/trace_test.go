package kafka_test

import (
	"context"
	"testing"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/MichaelRayven/go-course/internal/infra/kafka"
)

func TestHeaderCarrierTraceRoundTrip(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	prop := propagation.TraceContext{}

	ctx, span := tp.Tracer("test").Start(context.Background(), "publish")
	defer span.End()

	var headers []kgo.RecordHeader
	prop.Inject(ctx, kafka.HeaderCarrier{Headers: &headers})

	if len(headers) == 0 {
		t.Fatalf("expected traceparent header to be injected")
	}

	extractedCtx := prop.Extract(context.Background(), kafka.HeaderCarrier{Headers: &headers})
	extractedSC := trace.SpanContextFromContext(extractedCtx)
	if extractedSC.TraceID() != span.SpanContext().TraceID() {
		t.Errorf("trace_id mismatch: got %s, want %s", extractedSC.TraceID(), span.SpanContext().TraceID())
	}
	if extractedSC.SpanID() != span.SpanContext().SpanID() {
		t.Errorf("span_id mismatch: got %s, want %s", extractedSC.SpanID(), span.SpanContext().SpanID())
	}
}

func TestHeaderCarrierOverwrite(t *testing.T) {
	headers := []kgo.RecordHeader{
		{Key: "traceparent", Value: []byte("old")},
	}
	carrier := kafka.HeaderCarrier{Headers: &headers}
	carrier.Set("traceparent", "new")

	if got := carrier.Get("traceparent"); got != "new" {
		t.Fatalf("got %q, want %q", got, "new")
	}
	if len(headers) != 1 {
		t.Fatalf("expected 1 header after overwrite, got %d", len(headers))
	}
	if keys := carrier.Keys(); len(keys) != 1 || keys[0] != "traceparent" {
		t.Fatalf("unexpected keys: %v", keys)
	}
}
