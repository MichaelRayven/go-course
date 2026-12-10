package kafka

import (
	"context"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
)

const (
	instrumentationScope = "github.com/MichaelRayven/go-course/internal/infra/kafka"
	attrDestinationName  = "messaging.destination.name"
)

type syncProducer interface {
	ProduceSync(ctx context.Context, rs ...*kgo.Record) kgo.ProduceResults
	Close()
}

// Producer publishes records to Kafka/Redpanda with W3C TraceContext
type Producer struct {
	client     syncProducer
	timeout    time.Duration
	tracer     trace.Tracer
	propagator propagation.TextMapPropagator
	duration   metric.Float64Histogram
}

// NewProducer creates a Kafka producer connected lazily to brokers.
// It does not ping the broker synchronously so service startup succeeds
// even when the broker is temporarily unavailable.
func NewProducer(
	brokers []string,
	timeout time.Duration,
	tp trace.TracerProvider,
	mp metric.MeterProvider,
	propagator propagation.TextMapPropagator,
) (*Producer, error) {
	client, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.AllowAutoTopicCreation(),
	)
	if err != nil {
		return nil, fmt.Errorf("create kafka producer client: %w", err)
	}

	p, err := NewProducerWithClient(client, timeout, tp, mp, propagator)
	if err != nil {
		client.Close()
		return nil, err
	}
	return p, nil
}

// NewProducerWithClient builds a Producer around an existing syncProducer
// implementation (used in unit tests).
func NewProducerWithClient(
	client syncProducer,
	timeout time.Duration,
	tp trace.TracerProvider,
	mp metric.MeterProvider,
	propagator propagation.TextMapPropagator,
) (*Producer, error) {
	if tp == nil {
		tp = nooptrace.NewTracerProvider()
	}
	if mp == nil {
		mp = noopmetric.NewMeterProvider()
	}
	if propagator == nil {
		propagator = propagation.TraceContext{}
	}

	meter := mp.Meter(instrumentationScope)
	duration, err := meter.Float64Histogram(
		"messaging.publish.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Duration of publishing a message to a broker topic."),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("create messaging.publish.duration histogram: %w", err)
	}

	return &Producer{
		client:     client,
		timeout:    timeout,
		tracer:     tp.Tracer(instrumentationScope),
		propagator: propagator,
		duration:   duration,
	}, nil
}

func (p *Producer) Publish(ctx context.Context, topic string, key, value []byte, headers []kgo.RecordHeader) error {
	spanCtx, span := p.tracer.Start(ctx, "publish",
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(attribute.String(attrDestinationName, topic)),
	)
	defer span.End()

	recHeaders := make([]kgo.RecordHeader, len(headers), len(headers)+2)
	copy(recHeaders, headers)
	p.propagator.Inject(spanCtx, HeaderCarrier{Headers: &recHeaders})

	rec := &kgo.Record{
		Topic:   topic,
		Key:     key,
		Value:   value,
		Headers: recHeaders,
	}

	pubCtx, cancel := context.WithTimeout(spanCtx, p.timeout)
	defer cancel()

	start := time.Now()
	err := p.client.ProduceSync(pubCtx, rec).FirstErr()
	p.duration.Record(spanCtx, time.Since(start).Seconds(), metric.WithAttributes(
		attribute.String(attrDestinationName, topic),
	))

	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("produce to topic %s: %w", topic, err)
	}

	span.SetStatus(codes.Ok, "")
	return nil
}

func (p *Producer) Close() {
	if p.client != nil {
		p.client.Close()
	}
}
