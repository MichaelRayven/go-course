package interceptor

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

const meterScope = "github.com/MichaelRayven/go-course/internal/grpc/interceptor"

// Metrics records rpc.server.duration (in seconds) labeled by rpc.method and
// rpc.grpc.status_code, matching the course observability specification.
func Metrics(mp metric.MeterProvider) (grpc.UnaryServerInterceptor, error) {
	meter := mp.Meter(meterScope)

	duration, err := meter.Float64Histogram(
		"rpc.server.duration",
		metric.WithUnit("s"),
		metric.WithDescription("Duration of incoming gRPC server calls."),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("create rpc.server.duration histogram: %w", err)
	}

	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)

		duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(
			attribute.String("rpc.method", info.FullMethod),
			attribute.String("rpc.grpc.status_code", status.Code(err).String()),
		))
		return resp, err
	}, nil
}
