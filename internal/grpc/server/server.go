package server

import (
	"fmt"
	"log/slog"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	tripv1 "github.com/MichaelRayven/go-course/internal/generated/trip/v1"
	"github.com/MichaelRayven/go-course/internal/grpc/interceptor"
)

type Observability struct {
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
	Propagator     propagation.TextMapPropagator
}

func New(tripSvc tripv1.TripServiceServer, obs Observability, logger *slog.Logger) (*grpc.Server, error) {
	tp := obs.TracerProvider
	if tp == nil {
		tp = nooptrace.NewTracerProvider()
	}
	mp := obs.MeterProvider
	if mp == nil {
		mp = noopmetric.NewMeterProvider()
	}
	prop := obs.Propagator
	if prop == nil {
		prop = propagation.TraceContext{}
	}

	metricsInt, err := interceptor.Metrics(mp)
	if err != nil {
		return nil, fmt.Errorf("create grpc metrics interceptor: %w", err)
	}

	srv := grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler(
			otelgrpc.WithTracerProvider(tp),
			otelgrpc.WithMeterProvider(noopmetric.NewMeterProvider()),
			otelgrpc.WithPropagators(prop),
		)),
		grpc.ChainUnaryInterceptor(
			interceptor.Logging(logger),
			metricsInt,
			interceptor.Recover(logger),
		),
	)

	tripv1.RegisterTripServiceServer(srv, tripSvc)

	healthSrv := health.NewServer()
	healthSrv.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthSrv.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(srv, healthSrv)

	reflection.Register(srv)

	return srv, nil
}
