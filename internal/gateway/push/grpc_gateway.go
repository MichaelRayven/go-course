package push

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pushv1 "github.com/MichaelRayven/go-course/internal/generated/push/v1"
)

type GRPCGateway struct {
	conn        *grpc.ClientConn
	client      pushv1.PushServiceClient
	timeout     time.Duration
	logger      *slog.Logger
	rpcDuration metric.Float64Histogram
	requests    metric.Int64Counter
	duration    metric.Float64Histogram
}

// NewGRPC creates a Push Service gateway backed by a single reusable gRPC
// client connection with W3C TraceContext propagation.
func NewGRPC(
	addr string,
	timeout time.Duration,
	tp trace.TracerProvider,
	mp metric.MeterProvider,
	propagator propagation.TextMapPropagator,
	logger *slog.Logger,
	dialOpts ...grpc.DialOption,
) (*GRPCGateway, error) {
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

	opts := make([]grpc.DialOption, 0, len(dialOpts)+2)
	opts = append(opts,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler(
			otelgrpc.WithTracerProvider(tp),
			otelgrpc.WithMeterProvider(noopmetric.NewMeterProvider()),
			otelgrpc.WithPropagators(propagator),
		)),
	)
	opts = append(opts, dialOpts...)

	conn, err := grpc.NewClient(addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}

	meter := mp.Meter(meterScope)

	rpcDuration, err := meter.Float64Histogram(
		"rpc.client.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Duration of outgoing gRPC client calls."),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("create rpc.client.duration histogram: %w", err)
	}

	requests, err := meter.Int64Counter(
		"tripgo.position_requests",
		metric.WithUnit("{request}"),
		metric.WithDescription("Number of location push requests."),
	)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("create requests counter: %w", err)
	}

	duration, err := meter.Float64Histogram(
		"tripgo.position_requests.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Duration of location push requests."),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("create duration histogram: %w", err)
	}

	return &GRPCGateway{
		conn:        conn,
		client:      pushv1.NewPushServiceClient(conn),
		timeout:     timeout,
		logger:      logger,
		rpcDuration: rpcDuration,
		requests:    requests,
		duration:    duration,
	}, nil
}

func (g *GRPCGateway) SendPositionRequest(ctx context.Context, recipientID, tripID uuid.UUID) error {
	callCtx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	start := time.Now()
	_, err := g.client.SendPush(callCtx, &pushv1.SendPushRequest{
		RequestId:   uuid.NewString(),
		RecipientId: recipientID.String(),
		Kind:        pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data: map[string]string{
			"trip_id": tripID.String(),
		},
	})
	elapsed := time.Since(start).Seconds()

	stCode := status.Code(err)
	g.rpcDuration.Record(ctx, elapsed, metric.WithAttributes(
		attribute.String("rpc.method", pushv1.PushService_SendPush_FullMethodName),
		attribute.String("rpc.grpc.status_code", stCode.String()),
	))

	if err != nil {
		result := "error"
		if stCode == codes.Canceled || errors.Is(err, context.Canceled) {
			result = "cancelled"
		}
		g.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
		g.duration.Record(ctx, elapsed, metric.WithAttributes(attribute.String("result", result)))

		g.logRPCError(ctx, stCode, tripID, err)
		return fmt.Errorf("send push via gRPC (%s): %w", stCode, err)
	}

	g.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "success")))
	g.duration.Record(ctx, elapsed, metric.WithAttributes(attribute.String("result", "success")))
	return nil
}

func (g *GRPCGateway) logRPCError(ctx context.Context, code codes.Code, tripID uuid.UUID, err error) {
	switch code {
	case codes.Unavailable:
		g.logger.WarnContext(ctx, "push service unavailable",
			"rpc.grpc.status_code", code.String(),
			"trip_id", tripID,
			"error", err,
		)
	case codes.DeadlineExceeded:
		g.logger.WarnContext(ctx, "push service deadline exceeded",
			"rpc.grpc.status_code", code.String(),
			"trip_id", tripID,
			"error", err,
		)
	case codes.ResourceExhausted:
		g.logger.WarnContext(ctx, "push service resource exhausted",
			"rpc.grpc.status_code", code.String(),
			"trip_id", tripID,
			"error", err,
		)
	case codes.Canceled:
		g.logger.DebugContext(ctx, "push request canceled",
			"rpc.grpc.status_code", code.String(),
			"trip_id", tripID,
		)
	default:
		g.logger.WarnContext(ctx, "push service call failed",
			"rpc.grpc.status_code", code.String(),
			"trip_id", tripID,
			"error", err,
		)
	}
}

func (g *GRPCGateway) Close() error {
	if g.conn == nil {
		return nil
	}
	return g.conn.Close()
}
