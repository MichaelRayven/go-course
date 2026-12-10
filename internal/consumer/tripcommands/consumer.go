package tripcommands

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	"github.com/MichaelRayven/go-course/internal/infra/kafka"
)

const (
	instrumentationScope = "github.com/MichaelRayven/go-course/internal/consumer/tripcommands"
	defaultCommitTimeout = 5 * time.Second
	lagQueryTimeout      = 2 * time.Second
)

type Config struct {
	Brokers       []string
	Topic         string
	DLQTopic      string
	Group         string
	CommitTimeout time.Duration
}

// Consumer reads CreateTripCommand records from Kafka with manual offset
// commits, per-partition sequential ordering, idempotent processing, DLQ
// forwarding, W3C TraceContext extraction, and consumer lag reporting.
type Consumer struct {
	client          *kgo.Client
	topic           string
	dlqTopic        string
	group           string
	commitTimeout   time.Duration
	processor       *Processor
	dlq             dlqPublisher
	tracer          trace.Tracer
	propagator      propagation.TextMapPropagator
	consumedCounter metric.Int64Counter
	lagReg          metric.Registration
	logger          *slog.Logger
	now             func() time.Time

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func New(
	cfg Config,
	processor *Processor,
	dlq dlqPublisher,
	tp trace.TracerProvider,
	mp metric.MeterProvider,
	propagator propagation.TextMapPropagator,
	logger *slog.Logger,
	now func() time.Time,
) (*Consumer, error) {
	client, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumerGroup(cfg.Group),
		kgo.ConsumeTopics(cfg.Topic),
		kgo.DisableAutoCommit(),
	)
	if err != nil {
		return nil, fmt.Errorf("create kafka consumer client: %w", err)
	}

	c, err := newWithClient(client, cfg, processor, dlq, tp, mp, propagator, logger, now)
	if err != nil {
		client.Close()
		return nil, err
	}
	return c, nil
}

// NewForTest constructs a Consumer without a live Kafka client so HandleRecord
// can be tested directly in unit tests.
func NewForTest(
	topic, dlqTopic string,
	processor *Processor,
	dlq dlqPublisher,
	tp trace.TracerProvider,
	mp metric.MeterProvider,
	propagator propagation.TextMapPropagator,
	logger *slog.Logger,
	now func() time.Time,
) (*Consumer, error) {
	return newWithClient(nil, Config{
		Topic:    topic,
		DLQTopic: dlqTopic,
	}, processor, dlq, tp, mp, propagator, logger, now)
}

func newWithClient(
	client *kgo.Client,
	cfg Config,
	processor *Processor,
	dlq dlqPublisher,
	tp trace.TracerProvider,
	mp metric.MeterProvider,
	propagator propagation.TextMapPropagator,
	logger *slog.Logger,
	now func() time.Time,
) (*Consumer, error) {
	if tp == nil {
		tp = nooptrace.NewTracerProvider()
	}
	if mp == nil {
		mp = noopmetric.NewMeterProvider()
	}
	if propagator == nil {
		propagator = propagation.TraceContext{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	commitTimeout := cfg.CommitTimeout
	if commitTimeout <= 0 {
		commitTimeout = defaultCommitTimeout
	}

	meter := mp.Meter(instrumentationScope)

	consumedCounter, err := meter.Int64Counter(
		"tripgo.commands.consumed",
		metric.WithUnit("{command}"),
		metric.WithDescription("Number of consumed trip commands by processing result."),
	)
	if err != nil {
		return nil, fmt.Errorf("create tripgo.commands.consumed counter: %w", err)
	}

	c := &Consumer{
		client:          client,
		topic:           cfg.Topic,
		dlqTopic:        cfg.DLQTopic,
		group:           cfg.Group,
		commitTimeout:   commitTimeout,
		processor:       processor,
		dlq:             dlq,
		tracer:          tp.Tracer(instrumentationScope),
		propagator:      propagator,
		consumedCounter: consumedCounter,
		logger:          logger,
		now:             now,
	}

	if client != nil {
		if err := c.registerLagGauge(meter); err != nil {
			return nil, err
		}
	}

	return c, nil
}

func (c *Consumer) registerLagGauge(meter metric.Meter) error {
	lagGauge, err := meter.Int64ObservableGauge(
		"tripgo.consumer.lag",
		metric.WithUnit("{message}"),
		metric.WithDescription("Total unread messages lag for the trip commands consumer group."),
	)
	if err != nil {
		return fmt.Errorf("create tripgo.consumer.lag gauge: %w", err)
	}

	adm := kadm.NewClient(c.client)
	reg, err := meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		lagCtx, cancel := context.WithTimeout(ctx, lagQueryTimeout)
		defer cancel()

		lags, lagErr := adm.Lag(lagCtx, c.group)
		if lagErr != nil {
			c.logger.WarnContext(ctx, "failed to fetch consumer lag", "group", c.group, "error", lagErr)
			return nil
		}

		var total int64
		if topicLag, ok := lags[c.group]; ok {
			if partLags, ok := topicLag.Lag[c.topic]; ok {
				for _, pl := range partLags {
					if pl.Lag > 0 {
						total += pl.Lag
					}
				}
			}
		}

		o.ObserveInt64(lagGauge, total)
		return nil
	}, lagGauge)
	if err != nil {
		return fmt.Errorf("register consumer lag callback: %w", err)
	}

	c.lagReg = reg
	return nil
}

func (c *Consumer) Start(ctx context.Context) {
	runCtx, cancel := context.WithCancel(ctx)
	c.cancel = cancel

	c.logger.Info("trip commands consumer started",
		"topic", c.topic,
		"group", c.group,
	)

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.run(runCtx)
	}()
}

func (c *Consumer) run(ctx context.Context) {
	for {
		fetches := c.client.PollFetches(ctx)
		if ctx.Err() != nil {
			return
		}

		fetches.EachError(func(topic string, partition int32, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			c.logger.WarnContext(ctx, "kafka fetch error",
				"topic", topic,
				"partition", partition,
				"error", err,
			)
		})

		var partWG sync.WaitGroup
		fetches.EachPartition(func(p kgo.FetchTopicPartition) {
			if len(p.Records) == 0 {
				return
			}
			partWG.Add(1)
			go func(records []*kgo.Record) {
				defer partWG.Done()
				c.processPartition(ctx, records)
			}(p.Records)
		})
		partWG.Wait()
	}
}

func (c *Consumer) processPartition(ctx context.Context, records []*kgo.Record) {
	for _, rec := range records {
		if ctx.Err() != nil {
			return
		}
		// Finish processing the current record even if shutdown starts mid-record.
		recordCtx := context.WithoutCancel(ctx)
		if !c.HandleRecord(recordCtx, rec) {
			return
		}

		commitCtx, cancel := context.WithTimeout(recordCtx, c.commitTimeout)
		err := c.client.CommitRecords(commitCtx, rec)
		cancel()
		if err != nil {
			c.logger.ErrorContext(recordCtx, "failed to commit kafka offset",
				"topic", rec.Topic,
				"partition", rec.Partition,
				"offset", rec.Offset,
				"error", err,
			)
			return
		}
	}
}

// HandleRecord processes a single Kafka record with W3C TraceContext extraction.
// It returns true when the offset is safe to commit (ok, duplicate, or forwarded to DLQ).
func (c *Consumer) HandleRecord(ctx context.Context, rec *kgo.Record) bool {
	parentCtx := c.propagator.Extract(ctx, kafka.HeaderCarrier{Headers: &rec.Headers})
	spanCtx, span := c.tracer.Start(parentCtx, "consume "+rec.Topic,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.destination.name", rec.Topic),
			attribute.Int("messaging.kafka.partition", int(rec.Partition)),
			attribute.Int64("messaging.kafka.offset", rec.Offset),
		),
	)
	defer span.End()

	cmd, reason, err := parseAndValidate(rec.Value)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, err.Error())
		return c.sendToDLQ(spanCtx, rec, reason, err)
	}

	result, err := c.processor.Process(spanCtx, cmd)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, err.Error())
		return c.sendToDLQ(spanCtx, rec, classifyError(err), err)
	}

	c.consumedCounter.Add(spanCtx, 1, metric.WithAttributes(attribute.String("result", string(result))))
	span.SetStatus(otelcodes.Ok, "")
	return true
}

func (c *Consumer) sendToDLQ(ctx context.Context, rec *kgo.Record, reason string, cause error) bool {
	headers := make([]kgo.RecordHeader, len(rec.Headers), len(rec.Headers)+6)
	copy(headers, rec.Headers)
	headers = append(headers,
		kgo.RecordHeader{Key: "dlq.reason", Value: []byte(reason)},
		kgo.RecordHeader{Key: "dlq.error", Value: []byte(cause.Error())},
		kgo.RecordHeader{Key: "dlq.original_topic", Value: []byte(rec.Topic)},
		kgo.RecordHeader{Key: "dlq.original_partition", Value: []byte(strconv.Itoa(int(rec.Partition)))},
		kgo.RecordHeader{Key: "dlq.original_offset", Value: []byte(strconv.FormatInt(rec.Offset, 10))},
		kgo.RecordHeader{Key: "dlq.occurred_at", Value: []byte(c.now().UTC().Format(time.RFC3339))},
	)

	if err := c.dlq.Publish(ctx, c.dlqTopic, rec.Key, rec.Value, headers); err != nil {
		c.logger.ErrorContext(ctx, "failed to forward command to DLQ",
			"topic", rec.Topic,
			"partition", rec.Partition,
			"offset", rec.Offset,
			"dlq_topic", c.dlqTopic,
			"reason", reason,
			"error", err,
		)
		return false
	}

	c.logger.ErrorContext(ctx, "command sent to DLQ",
		"topic", rec.Topic,
		"partition", rec.Partition,
		"offset", rec.Offset,
		"dlq_topic", c.dlqTopic,
		"reason", reason,
		"error", cause,
	)
	c.consumedCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("result", string(ResultDLQ))))
	return true
}

func (c *Consumer) Stop(ctx context.Context) error {
	if c.cancel != nil {
		c.cancel()
	}

	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()

	var stopErr error
	select {
	case <-done:
	case <-ctx.Done():
		stopErr = fmt.Errorf("stop trip commands consumer: %w", ctx.Err())
	}

	if c.lagReg != nil {
		_ = c.lagReg.Unregister()
	}
	if c.client != nil {
		c.client.Close()
	}

	c.logger.Info("trip commands consumer stopped")
	return stopErr
}

func classifyError(err error) string {
	var vErr *trip.ValidationError
	switch {
	case errors.As(err, &vErr):
		return reasonValidationError
	case errors.Is(err, trip.ErrDriverBusy):
		return reasonDriverBusy
	default:
		return reasonProcessingError
	}
}
