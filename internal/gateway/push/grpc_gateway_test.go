package push_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/MichaelRayven/go-course/internal/gateway/push"
	pushv1 "github.com/MichaelRayven/go-course/internal/generated/push/v1"
)

type fakePushServer struct {
	pushv1.UnimplementedPushServiceServer
	fn func(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error)
}

func (f *fakePushServer) SendPush(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	return f.fn(ctx, req)
}

func setupGRPCGateway(t *testing.T, timeout time.Duration, fake *fakePushServer) (*push.GRPCGateway, *sdktrace.TracerProvider, *sdkmetric.ManualReader) {
	t.Helper()

	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExporter))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	prop := propagation.TraceContext{}

	srv := grpc.NewServer(grpc.StatsHandler(otelgrpc.NewServerHandler(
		otelgrpc.WithTracerProvider(tp),
		otelgrpc.WithPropagators(prop),
	)))
	pushv1.RegisterPushServiceServer(srv, fake)

	lis := bufconn.Listen(1024 * 1024)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.GracefulStop()
		_ = lis.Close()
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	gw, err := push.NewGRPC(
		"passthrough:///bufnet",
		timeout,
		tp,
		mp,
		prop,
		logger,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
	)
	if err != nil {
		t.Fatalf("push.NewGRPC: %v", err)
	}
	t.Cleanup(func() { _ = gw.Close() })

	return gw, tp, reader
}

func TestGRPCGatewaySendSuccessAndTracing(t *testing.T) {
	var gotReq *pushv1.SendPushRequest
	var serverTraceID trace.TraceID

	fake := &fakePushServer{
		fn: func(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
			gotReq = req
			serverTraceID = trace.SpanContextFromContext(ctx).TraceID()
			return &pushv1.SendPushResponse{
				MessageId:  "msg-1",
				AcceptedAt: timestamppb.Now(),
			}, nil
		},
	}

	gw, tp, reader := setupGRPCGateway(t, time.Second, fake)

	recipientID := uuid.New()
	tripID := uuid.New()

	rootCtx, rootSpan := tp.Tracer("test").Start(context.Background(), "worker-task")
	rootTraceID := rootSpan.SpanContext().TraceID()

	err := gw.SendPositionRequest(rootCtx, recipientID, tripID)
	rootSpan.End()
	if err != nil {
		t.Fatalf("SendPositionRequest error: %v", err)
	}

	if gotReq == nil || gotReq.GetRecipientId() != recipientID.String() {
		t.Fatalf("unexpected request: %+v", gotReq)
	}
	if gotReq.GetKind() != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION {
		t.Errorf("kind = %v, want REQUEST_POSITION", gotReq.GetKind())
	}
	if gotReq.GetData()["trip_id"] != tripID.String() {
		t.Errorf("data.trip_id = %q, want %q", gotReq.GetData()["trip_id"], tripID.String())
	}
	if serverTraceID != rootTraceID {
		t.Errorf("trace_id not propagated: server=%s, client=%s", serverTraceID, rootTraceID)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	foundRPC := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "rpc.client.duration" {
				foundRPC = true
			}
		}
	}
	if !foundRPC {
		t.Fatalf("metric rpc.client.duration not recorded")
	}
}

func TestGRPCGatewayErrorCodesAndTimeout(t *testing.T) {
	cases := []struct {
		name     string
		timeout  time.Duration
		handler  func(ctx context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error)
		wantCode codes.Code
	}{
		{
			name:    "unavailable",
			timeout: time.Second,
			handler: func(_ context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
				return nil, status.Error(codes.Unavailable, "service down")
			},
			wantCode: codes.Unavailable,
		},
		{
			name:    "resource exhausted",
			timeout: time.Second,
			handler: func(_ context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
				return nil, status.Error(codes.ResourceExhausted, "rate limited")
			},
			wantCode: codes.ResourceExhausted,
		},
		{
			name:    "deadline exceeded by client timeout",
			timeout: 30 * time.Millisecond,
			handler: func(ctx context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
				<-ctx.Done()
				return nil, status.FromContextError(ctx.Err()).Err()
			},
			wantCode: codes.DeadlineExceeded,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw, _, _ := setupGRPCGateway(t, tc.timeout, &fakePushServer{fn: tc.handler})

			err := gw.SendPositionRequest(context.Background(), uuid.New(), uuid.New())
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if got := status.Code(err); got != tc.wantCode {
				// status.Code unwraps errors since grpc v1.54+ via GRPCStatus interface;
				// verify via status.FromError as well.
				if st, ok := status.FromError(err); !ok || st.Code() != tc.wantCode {
					t.Fatalf("got code %s (err=%v), want %s", got, err, tc.wantCode)
				}
			}
		})
	}
}
