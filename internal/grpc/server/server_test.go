package server_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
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
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/MichaelRayven/go-course/internal/domain/trip"
	tripv1 "github.com/MichaelRayven/go-course/internal/generated/trip/v1"
	grpcserver "github.com/MichaelRayven/go-course/internal/grpc/server"
	tripgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip"
	creategrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/create"
	finishgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/finish"
	getgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/get"
	createposgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/position/create"
	listposgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/position/list"
	createuc "github.com/MichaelRayven/go-course/internal/usecase/trip/create"
	createposuc "github.com/MichaelRayven/go-course/internal/usecase/trip/position/create"
)

type stubCreateUC struct {
	fn func(ctx context.Context, input createuc.Input) (*trip.Trip, error)
}

func (s *stubCreateUC) Execute(ctx context.Context, input createuc.Input) (*trip.Trip, error) {
	return s.fn(ctx, input)
}

type stubGetUC struct {
	fn func(ctx context.Context, id uuid.UUID) (*trip.Trip, error)
}

func (s *stubGetUC) Execute(ctx context.Context, id uuid.UUID) (*trip.Trip, error) {
	return s.fn(ctx, id)
}

type stubFinishUC struct {
	fn func(ctx context.Context, id uuid.UUID) (*trip.Trip, error)
}

func (s *stubFinishUC) Execute(ctx context.Context, id uuid.UUID) (*trip.Trip, error) {
	return s.fn(ctx, id)
}

type stubCreatePosUC struct {
	fn func(ctx context.Context, input createposuc.Input) (*trip.Position, error)
}

func (s *stubCreatePosUC) Execute(ctx context.Context, input createposuc.Input) (*trip.Position, error) {
	return s.fn(ctx, input)
}

type stubListPosUC struct {
	fn func(ctx context.Context, tripID uuid.UUID) ([]trip.Position, error)
}

func (s *stubListPosUC) Execute(ctx context.Context, tripID uuid.UUID) ([]trip.Position, error) {
	return s.fn(ctx, tripID)
}

type testEnv struct {
	client       tripv1.TripServiceClient
	healthClient healthpb.HealthClient
	spanExporter *tracetest.InMemoryExporter
	metricReader *sdkmetric.ManualReader
	tp           *sdktrace.TracerProvider
	createStub   *stubCreateUC
	getStub      *stubGetUC
	finishStub   *stubFinishUC
	createPos    *stubCreatePosUC
	listPos      *stubListPosUC
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExporter))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	metricReader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricReader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	prop := propagation.TraceContext{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	env := &testEnv{
		spanExporter: spanExporter,
		metricReader: metricReader,
		tp:           tp,
		createStub:   &stubCreateUC{},
		getStub:      &stubGetUC{},
		finishStub:   &stubFinishUC{},
		createPos:    &stubCreatePosUC{},
		listPos:      &stubListPosUC{},
	}

	tripSvc := tripgrpc.NewServer(tripgrpc.Handlers{
		Create:         creategrpc.New(env.createStub),
		Get:            getgrpc.New(env.getStub),
		Finish:         finishgrpc.New(env.finishStub),
		CreatePosition: createposgrpc.New(env.createPos),
		ListPositions:  listposgrpc.New(env.listPos),
	})

	srv, err := grpcserver.New(tripSvc, grpcserver.Observability{
		TracerProvider: tp,
		MeterProvider:  mp,
		Propagator:     prop,
	}, logger)
	if err != nil {
		t.Fatalf("grpcserver.New: %v", err)
	}

	lis := bufconn.Listen(1024 * 1024)
	go func() {
		_ = srv.Serve(lis)
	}()
	t.Cleanup(func() {
		srv.GracefulStop()
		_ = lis.Close()
	})

	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler(
			otelgrpc.WithTracerProvider(tp),
			otelgrpc.WithPropagators(prop),
		)),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	env.client = tripv1.NewTripServiceClient(conn)
	env.healthClient = healthpb.NewHealthClient(conn)
	return env
}

func sampleTrip() *trip.Trip {
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	return &trip.Trip{
		ID:         uuid.New(),
		UserID:     uuid.New(),
		DriverID:   uuid.New(),
		StartPoint: trip.Coordinates{Latitude: 59.9398, Longitude: 30.3146},
		EndPoint:   trip.Coordinates{Latitude: 59.9290, Longitude: 30.3626},
		Price:      1450,
		Status:     trip.StatusActive,
		StartedAt:  now,
	}
}

func TestCreateTrip(t *testing.T) {
	env := newTestEnv(t)
	tr := sampleTrip()

	validReq := &tripv1.CreateTripRequest{
		UserId:     tr.UserID.String(),
		DriverId:   tr.DriverID.String(),
		StartPoint: &tripv1.Coordinates{Latitude: tr.StartPoint.Latitude, Longitude: tr.StartPoint.Longitude},
		EndPoint:   &tripv1.Coordinates{Latitude: tr.EndPoint.Latitude, Longitude: tr.EndPoint.Longitude},
		Price:      tr.Price,
	}

	t.Run("success", func(t *testing.T) {
		env.createStub.fn = func(_ context.Context, _ createuc.Input) (*trip.Trip, error) {
			return tr, nil
		}
		got, err := env.client.CreateTrip(context.Background(), validReq)
		if err != nil {
			t.Fatalf("CreateTrip error: %v", err)
		}
		if got.GetId() != tr.ID.String() || got.GetPrice() != tr.Price {
			t.Fatalf("unexpected trip: %+v", got)
		}
	})

	errCases := []struct {
		name     string
		req      *tripv1.CreateTripRequest
		ucErr    error
		wantCode codes.Code
	}{
		{
			name:     "invalid user_id",
			req:      &tripv1.CreateTripRequest{UserId: "bad"},
			wantCode: codes.InvalidArgument,
		},
		{
			name:     "validation error from usecase",
			req:      validReq,
			ucErr:    &trip.ValidationError{Field: "Price", Reason: "cannot be negative"},
			wantCode: codes.InvalidArgument,
		},
		{
			name:     "driver busy",
			req:      validReq,
			ucErr:    trip.ErrDriverBusy,
			wantCode: codes.AlreadyExists,
		},
		{
			name:     "internal error",
			req:      validReq,
			ucErr:    errors.New("db down"),
			wantCode: codes.Internal,
		},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			env.createStub.fn = func(_ context.Context, _ createuc.Input) (*trip.Trip, error) {
				return nil, tc.ucErr
			}
			_, err := env.client.CreateTrip(context.Background(), tc.req)
			if got := status.Code(err); got != tc.wantCode {
				t.Fatalf("code = %s, want %s (err=%v)", got, tc.wantCode, err)
			}
		})
	}

	t.Run("NaN coordinates return InvalidArgument", func(t *testing.T) {
		env.createStub.fn = func(_ context.Context, input createuc.Input) (*trip.Trip, error) {
			return trip.New(uuid.New(), input.UserID, input.DriverID, input.StartPoint, input.EndPoint, input.Price, time.Now().UTC())
		}
		nanReq := &tripv1.CreateTripRequest{
			UserId:     tr.UserID.String(),
			DriverId:   tr.DriverID.String(),
			StartPoint: &tripv1.Coordinates{Latitude: math.NaN(), Longitude: 30.3146},
			EndPoint:   &tripv1.Coordinates{Latitude: 59.9290, Longitude: 30.3626},
			Price:      tr.Price,
		}
		_, err := env.client.CreateTrip(context.Background(), nanReq)
		if got := status.Code(err); got != codes.InvalidArgument {
			t.Fatalf("code = %s, want InvalidArgument (err=%v)", got, err)
		}
	})
}

func TestGetAndFinishTrip(t *testing.T) {
	env := newTestEnv(t)
	tr := sampleTrip()

	t.Run("GetTrip success", func(t *testing.T) {
		env.getStub.fn = func(_ context.Context, id uuid.UUID) (*trip.Trip, error) {
			if id != tr.ID {
				t.Fatalf("got id %v, want %v", id, tr.ID)
			}
			return tr, nil
		}
		got, err := env.client.GetTrip(context.Background(), &tripv1.GetTripRequest{TripId: tr.ID.String()})
		if err != nil || got.GetId() != tr.ID.String() {
			t.Fatalf("GetTrip = %v, %v", got, err)
		}
	})

	t.Run("GetTrip not found", func(t *testing.T) {
		env.getStub.fn = func(_ context.Context, _ uuid.UUID) (*trip.Trip, error) {
			return nil, trip.ErrTripNotFound
		}
		_, err := env.client.GetTrip(context.Background(), &tripv1.GetTripRequest{TripId: tr.ID.String()})
		if status.Code(err) != codes.NotFound {
			t.Fatalf("code = %s, want NotFound", status.Code(err))
		}
	})

	t.Run("GetTrip invalid uuid", func(t *testing.T) {
		_, err := env.client.GetTrip(context.Background(), &tripv1.GetTripRequest{TripId: "invalid"})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("code = %s, want InvalidArgument", status.Code(err))
		}
	})

	t.Run("FinishTrip success", func(t *testing.T) {
		finishedAt := tr.StartedAt.Add(10 * time.Minute)
		done := *tr
		done.Status = trip.StatusCompleted
		done.FinishedAt = &finishedAt

		env.finishStub.fn = func(_ context.Context, _ uuid.UUID) (*trip.Trip, error) {
			return &done, nil
		}
		got, err := env.client.FinishTrip(context.Background(), &tripv1.FinishTripRequest{TripId: tr.ID.String()})
		if err != nil || got.GetStatus() != tripv1.TripStatus_TRIP_STATUS_COMPLETED {
			t.Fatalf("FinishTrip = %v, %v", got, err)
		}
	})

	t.Run("FinishTrip already completed", func(t *testing.T) {
		env.finishStub.fn = func(_ context.Context, _ uuid.UUID) (*trip.Trip, error) {
			return nil, trip.ErrTripCompleted
		}
		_, err := env.client.FinishTrip(context.Background(), &tripv1.FinishTripRequest{TripId: tr.ID.String()})
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("code = %s, want FailedPrecondition", status.Code(err))
		}
	})
}

func TestPositionsRPCs(t *testing.T) {
	env := newTestEnv(t)
	tripID := uuid.New()
	t0 := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)

	t.Run("AddPosition success", func(t *testing.T) {
		env.createPos.fn = func(_ context.Context, input createposuc.Input) (*trip.Position, error) {
			return &trip.Position{
				ID:          7,
				TripID:      input.TripID,
				Coordinates: input.Coordinates,
				RecordedAt:  input.RecordedAt,
			}, nil
		}
		got, err := env.client.AddPosition(context.Background(), &tripv1.AddPositionRequest{
			TripId:      tripID.String(),
			Coordinates: &tripv1.Coordinates{Latitude: 59.93, Longitude: 30.31},
			RecordedAt:  timestamppb.New(t0),
		})
		if err != nil || got.GetId() != 7 {
			t.Fatalf("AddPosition = %v, %v", got, err)
		}
	})

	t.Run("AddPosition trip completed", func(t *testing.T) {
		env.createPos.fn = func(_ context.Context, _ createposuc.Input) (*trip.Position, error) {
			return nil, trip.ErrTripCompleted
		}
		_, err := env.client.AddPosition(context.Background(), &tripv1.AddPositionRequest{
			TripId:      tripID.String(),
			Coordinates: &tripv1.Coordinates{Latitude: 59.93, Longitude: 30.31},
			RecordedAt:  timestamppb.New(t0),
		})
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("code = %s, want FailedPrecondition", status.Code(err))
		}
	})

	t.Run("AddPosition NaN coordinates return InvalidArgument", func(t *testing.T) {
		env.createPos.fn = func(_ context.Context, input createposuc.Input) (*trip.Position, error) {
			return trip.NewPosition(input.TripID, input.Coordinates, input.RecordedAt, t0)
		}
		_, err := env.client.AddPosition(context.Background(), &tripv1.AddPositionRequest{
			TripId:      tripID.String(),
			Coordinates: &tripv1.Coordinates{Latitude: 59.93, Longitude: math.NaN()},
			RecordedAt:  timestamppb.New(t0),
		})
		if got := status.Code(err); got != codes.InvalidArgument {
			t.Fatalf("code = %s, want InvalidArgument (err=%v)", got, err)
		}
	})

	t.Run("ListPositions with filters", func(t *testing.T) {
		env.listPos.fn = func(_ context.Context, _ uuid.UUID) ([]trip.Position, error) {
			return []trip.Position{
				{ID: 1, TripID: tripID, RecordedAt: t0},
				{ID: 2, TripID: tripID, RecordedAt: t0.Add(time.Minute)},
				{ID: 3, TripID: tripID, RecordedAt: t0.Add(2 * time.Minute)},
			}, nil
		}
		resp, err := env.client.ListPositions(context.Background(), &tripv1.ListPositionsRequest{
			TripId: tripID.String(),
			From:   timestamppb.New(t0.Add(30 * time.Second)),
			Limit:  1,
		})
		if err != nil {
			t.Fatalf("ListPositions error: %v", err)
		}
		if len(resp.GetPositions()) != 1 || resp.GetPositions()[0].GetId() != 2 {
			t.Fatalf("unexpected positions: %+v", resp.GetPositions())
		}
	})

	t.Run("ListPositions invalid range", func(t *testing.T) {
		_, err := env.client.ListPositions(context.Background(), &tripv1.ListPositionsRequest{
			TripId: tripID.String(),
			From:   timestamppb.New(t0.Add(time.Minute)),
			To:     timestamppb.New(t0),
		})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("code = %s, want InvalidArgument", status.Code(err))
		}
	})
}

func TestInterceptorsHealthAndTracing(t *testing.T) {
	env := newTestEnv(t)
	tr := sampleTrip()

	t.Run("health check serving", func(t *testing.T) {
		resp, err := env.healthClient.Check(context.Background(), &healthpb.HealthCheckRequest{
			Service: tripv1.TripService_ServiceDesc.ServiceName,
		})
		if err != nil || resp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
			t.Fatalf("health = %v, %v", resp, err)
		}
	})

	t.Run("recover catches panic", func(t *testing.T) {
		env.getStub.fn = func(_ context.Context, _ uuid.UUID) (*trip.Trip, error) {
			panic("boom")
		}
		_, err := env.client.GetTrip(context.Background(), &tripv1.GetTripRequest{TripId: tr.ID.String()})
		if status.Code(err) != codes.Internal {
			t.Fatalf("code = %s, want Internal", status.Code(err))
		}
	})

	t.Run("W3C TraceContext propagated and rpc.server.duration recorded", func(t *testing.T) {
		env.spanExporter.Reset()

		var serverTraceID trace.TraceID
		env.getStub.fn = func(ctx context.Context, _ uuid.UUID) (*trip.Trip, error) {
			serverTraceID = trace.SpanContextFromContext(ctx).TraceID()
			return tr, nil
		}

		rootCtx, rootSpan := env.tp.Tracer("test").Start(context.Background(), "client-root")
		rootTraceID := rootSpan.SpanContext().TraceID()

		_, err := env.client.GetTrip(rootCtx, &tripv1.GetTripRequest{TripId: tr.ID.String()})
		rootSpan.End()
		if err != nil {
			t.Fatalf("GetTrip error: %v", err)
		}
		if serverTraceID != rootTraceID {
			t.Fatalf("trace_id not propagated: server=%s, client=%s", serverTraceID, rootTraceID)
		}

		var rm metricdata.ResourceMetrics
		if err := env.metricReader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}

		found := false
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name == "rpc.server.duration" {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("metric rpc.server.duration not found")
		}
	})
}
