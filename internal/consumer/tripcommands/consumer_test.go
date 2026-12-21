package tripcommands_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/mock/gomock"

	"github.com/MichaelRayven/go-course/internal/consumer/tripcommands"
	"github.com/MichaelRayven/go-course/internal/domain/trip"
	"github.com/MichaelRayven/go-course/internal/infra/kafka"
	createuc "github.com/MichaelRayven/go-course/internal/usecase/trip/create"
)

const (
	testCommandsTopic = "trip.commands.v1"
	testDLQTopic      = "trip.commands.v1.dlq"
)

type consumerMocks struct {
	creator *MocktripCreator
	inbox   *MockcommandInbox
	tx      *MocktxManager
	dlq     *MockdlqPublisher
}

func setupConsumer(t *testing.T, tp trace.TracerProvider) (*tripcommands.Consumer, consumerMocks, time.Time) {
	t.Helper()

	ctrl := gomock.NewController(t)
	m := consumerMocks{
		creator: NewMocktripCreator(ctrl),
		inbox:   NewMockcommandInbox(ctrl),
		tx:      NewMocktxManager(ctrl),
		dlq:     NewMockdlqPublisher(ctrl),
	}

	fixedNow := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return fixedNow }

	proc := tripcommands.NewProcessor(m.creator, m.inbox, m.tx, now)

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	c, err := tripcommands.NewForTest(
		testCommandsTopic,
		testDLQTopic,
		proc,
		m.dlq,
		tp,
		mp,
		propagation.TraceContext{},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		now,
	)
	if err != nil {
		t.Fatalf("NewForTest: %v", err)
	}

	return c, m, fixedNow
}

func (m consumerMocks) runTx() {
	m.tx.EXPECT().Do(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, fn func(ctx context.Context) error) error {
			return fn(ctx)
		})
}

func validCommandJSON(cmdID, userID, driverID uuid.UUID) []byte {
	return []byte(`{
		"command_id": "` + cmdID.String() + `",
		"user_id": "` + userID.String() + `",
		"driver_id": "` + driverID.String() + `",
		"start_point": {"latitude": 59.9398, "longitude": 30.3146},
		"end_point": {"latitude": 59.9290, "longitude": 30.3626},
		"price": 1450,
		"issued_at": "2026-08-24T12:00:00Z",
		"unknown_future_field": "ignored"
	}`)
}

func TestHandleRecordValidCommand(t *testing.T) {
	c, m, fixedNow := setupConsumer(t, nil)

	cmdID := uuid.New()
	userID := uuid.New()
	driverID := uuid.New()
	tripID := uuid.New()

	m.runTx()
	m.inbox.EXPECT().Exists(gomock.Any(), cmdID).Return(false, nil)
	m.creator.EXPECT().Execute(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, in createuc.Input) (*trip.Trip, error) {
			if in.UserID != userID || in.DriverID != driverID || in.Price != 1450 {
				t.Errorf("unexpected input: %+v", in)
			}
			return &trip.Trip{ID: tripID}, nil
		})
	m.inbox.EXPECT().MarkProcessed(gomock.Any(), cmdID, tripID, fixedNow).Return(true, nil)

	rec := &kgo.Record{
		Topic:     testCommandsTopic,
		Partition: 0,
		Offset:    10,
		Key:       []byte(driverID.String()),
		Value:     validCommandJSON(cmdID, userID, driverID),
	}

	if ok := c.HandleRecord(context.Background(), rec); !ok {
		t.Fatalf("expected HandleRecord to return true for valid command")
	}
}

func TestHandleRecordDuplicateDoesNotCreateTrip(t *testing.T) {
	c, m, _ := setupConsumer(t, nil)

	cmdID := uuid.New()
	userID := uuid.New()
	driverID := uuid.New()

	m.runTx()
	m.inbox.EXPECT().Exists(gomock.Any(), cmdID).Return(true, nil)
	// creator.Execute and dlq.Publish must NOT be called.

	rec := &kgo.Record{
		Topic: testCommandsTopic,
		Key:   []byte(driverID.String()),
		Value: validCommandJSON(cmdID, userID, driverID),
	}

	if ok := c.HandleRecord(context.Background(), rec); !ok {
		t.Fatalf("expected HandleRecord to return true for duplicate")
	}
}

func TestHandleRecordConcurrentDuplicateRace(t *testing.T) {
	c, m, _ := setupConsumer(t, nil)

	cmdID := uuid.New()
	userID := uuid.New()
	driverID := uuid.New()

	m.runTx()
	// First check inside tx sees false, then concurrent tx commits and trips unique index returns ErrDriverBusy.
	gomock.InOrder(
		m.inbox.EXPECT().Exists(gomock.Any(), cmdID).Return(false, nil),
		m.creator.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(nil, trip.ErrDriverBusy),
		m.inbox.EXPECT().Exists(gomock.Any(), cmdID).Return(true, nil),
	)

	rec := &kgo.Record{
		Topic: testCommandsTopic,
		Key:   []byte(driverID.String()),
		Value: validCommandJSON(cmdID, userID, driverID),
	}

	if ok := c.HandleRecord(context.Background(), rec); !ok {
		t.Fatalf("expected HandleRecord to return true for concurrent duplicate")
	}
}

func TestHandleRecordInvalidJSONGoesToDLQAndDoesNotBlockNext(t *testing.T) {
	c, m, fixedNow := setupConsumer(t, nil)

	badBody := []byte(`{not valid json`)
	badKey := []byte("driver-bad")

	m.dlq.EXPECT().
		Publish(gomock.Any(), testDLQTopic, badKey, badBody, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _, _ []byte, headers []kgo.RecordHeader) error {
			hdrs := make(map[string]string, len(headers))
			for _, h := range headers {
				hdrs[h.Key] = string(h.Value)
			}
			if hdrs["dlq.reason"] != "invalid_json" {
				t.Errorf("dlq.reason = %q, want invalid_json", hdrs["dlq.reason"])
			}
			if hdrs["dlq.error"] == "" {
				t.Errorf("dlq.error must not be empty")
			}
			if hdrs["dlq.original_topic"] != testCommandsTopic {
				t.Errorf("dlq.original_topic = %q, want %s", hdrs["dlq.original_topic"], testCommandsTopic)
			}
			if hdrs["dlq.original_partition"] != "2" {
				t.Errorf("dlq.original_partition = %q, want 2", hdrs["dlq.original_partition"])
			}
			if hdrs["dlq.original_offset"] != "42" {
				t.Errorf("dlq.original_offset = %q, want 42", hdrs["dlq.original_offset"])
			}
			if hdrs["dlq.occurred_at"] != fixedNow.Format(time.RFC3339) {
				t.Errorf("dlq.occurred_at = %q, want %s", hdrs["dlq.occurred_at"], fixedNow.Format(time.RFC3339))
			}
			return nil
		})

	badRec := &kgo.Record{
		Topic:     testCommandsTopic,
		Partition: 2,
		Offset:    42,
		Key:       badKey,
		Value:     badBody,
	}
	if ok := c.HandleRecord(context.Background(), badRec); !ok {
		t.Fatalf("expected HandleRecord to return true after DLQ forward")
	}

	// Next valid message in the same partition must still be processed normally.
	cmdID, userID, driverID, tripID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	m.runTx()
	m.inbox.EXPECT().Exists(gomock.Any(), cmdID).Return(false, nil)
	m.creator.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(&trip.Trip{ID: tripID}, nil)
	m.inbox.EXPECT().MarkProcessed(gomock.Any(), cmdID, tripID, fixedNow).Return(true, nil)

	goodRec := &kgo.Record{
		Topic:     testCommandsTopic,
		Partition: 2,
		Offset:    43,
		Key:       []byte(driverID.String()),
		Value:     validCommandJSON(cmdID, userID, driverID),
	}
	if ok := c.HandleRecord(context.Background(), goodRec); !ok {
		t.Fatalf("expected HandleRecord to return true for subsequent valid record")
	}
}

func TestHandleRecordDLQFailureReturnsFalse(t *testing.T) {
	c, m, _ := setupConsumer(t, nil)

	m.dlq.EXPECT().
		Publish(gomock.Any(), testDLQTopic, gomock.Any(), gomock.Any(), gomock.Any()).
		Return(errors.New("broker unavailable"))

	rec := &kgo.Record{
		Topic: testCommandsTopic,
		Value: []byte(`{broken`),
	}
	if ok := c.HandleRecord(context.Background(), rec); ok {
		t.Fatalf("expected HandleRecord to return false when DLQ publish fails")
	}
}

func TestProcessPartitionRewindsOnDLQFailure(t *testing.T) {
	c, m, _ := setupConsumer(t, nil)

	m.dlq.EXPECT().
		Publish(gomock.Any(), testDLQTopic, gomock.Any(), gomock.Any(), gomock.Any()).
		Return(errors.New("broker unavailable"))

	rec0 := &kgo.Record{Topic: testCommandsTopic, Partition: 0, Offset: 0, Value: []byte(`{broken`)}
	rec1 := &kgo.Record{Topic: testCommandsTopic, Partition: 0, Offset: 1, Value: validCommandJSON(uuid.New(), uuid.New(), uuid.New())}

	var committed []int64
	failed := c.ProcessPartition(context.Background(), []*kgo.Record{rec0, rec1}, func(_ context.Context, r *kgo.Record) error {
		committed = append(committed, r.Offset)
		return nil
	})

	if failed == nil || failed.Offset != 0 {
		t.Fatalf("expected rewind to offset 0, got %+v", failed)
	}
	if len(committed) != 0 {
		t.Fatalf("expected no committed offsets, got %v", committed)
	}
}

func TestProcessPartitionRewindsOnCommitFailure(t *testing.T) {
	c, m, fixedNow := setupConsumer(t, nil)

	cmd0, user0, driver0, trip0 := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	cmd1, user1, driver1, trip1 := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	m.runTx()
	m.runTx()
	gomock.InOrder(
		m.inbox.EXPECT().Exists(gomock.Any(), cmd0).Return(false, nil),
		m.creator.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(&trip.Trip{ID: trip0}, nil),
		m.inbox.EXPECT().MarkProcessed(gomock.Any(), cmd0, trip0, fixedNow).Return(true, nil),
		m.inbox.EXPECT().Exists(gomock.Any(), cmd1).Return(false, nil),
		m.creator.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(&trip.Trip{ID: trip1}, nil),
		m.inbox.EXPECT().MarkProcessed(gomock.Any(), cmd1, trip1, fixedNow).Return(true, nil),
	)

	rec0 := &kgo.Record{Topic: testCommandsTopic, Partition: 0, Offset: 0, Value: validCommandJSON(cmd0, user0, driver0)}
	rec1 := &kgo.Record{Topic: testCommandsTopic, Partition: 0, Offset: 1, Value: validCommandJSON(cmd1, user1, driver1)}
	rec2 := &kgo.Record{Topic: testCommandsTopic, Partition: 0, Offset: 2, Value: validCommandJSON(uuid.New(), uuid.New(), uuid.New())}

	failed := c.ProcessPartition(context.Background(), []*kgo.Record{rec0, rec1, rec2}, func(_ context.Context, r *kgo.Record) error {
		if r.Offset == 1 {
			return errors.New("commit failed")
		}
		return nil
	})

	if failed == nil || failed.Offset != 1 {
		t.Fatalf("expected rewind to offset 1, got %+v", failed)
	}
}

func TestHandleRecordPropagatesW3CTraceContext(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	c, m, fixedNow := setupConsumer(t, tp)

	cmdID, userID, driverID, tripID := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	// Simulate producer span injecting W3C TraceContext into Kafka headers.
	prop := propagation.TraceContext{}
	pubCtx, pubSpan := tp.Tracer("producer").Start(context.Background(), "publish")
	pubTraceID := pubSpan.SpanContext().TraceID()
	pubSpanID := pubSpan.SpanContext().SpanID()

	var headers []kgo.RecordHeader
	prop.Inject(pubCtx, kafka.HeaderCarrier{Headers: &headers})
	pubSpan.End()

	var gotTraceID trace.TraceID
	m.runTx()
	m.inbox.EXPECT().Exists(gomock.Any(), cmdID).Return(false, nil)
	m.creator.EXPECT().Execute(gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, _ createuc.Input) (*trip.Trip, error) {
			gotTraceID = trace.SpanContextFromContext(ctx).TraceID()
			return &trip.Trip{ID: tripID}, nil
		})
	m.inbox.EXPECT().MarkProcessed(gomock.Any(), cmdID, tripID, fixedNow).Return(true, nil)

	rec := &kgo.Record{
		Topic:   testCommandsTopic,
		Headers: headers,
		Value:   validCommandJSON(cmdID, userID, driverID),
	}

	if ok := c.HandleRecord(context.Background(), rec); !ok {
		t.Fatalf("HandleRecord returned false")
	}

	if gotTraceID != pubTraceID {
		t.Fatalf("creator trace_id = %s, want %s", gotTraceID, pubTraceID)
	}

	var foundConsumeSpan bool
	for _, s := range exporter.GetSpans() {
		if s.Name == "consume "+testCommandsTopic {
			foundConsumeSpan = true
			if s.SpanContext.TraceID() != pubTraceID {
				t.Errorf("consume span trace_id = %s, want %s", s.SpanContext.TraceID(), pubTraceID)
			}
			if s.Parent.SpanID() != pubSpanID {
				t.Errorf("consume span parent = %s, want publish span %s", s.Parent.SpanID(), pubSpanID)
			}
		}
	}
	if !foundConsumeSpan {
		t.Fatalf("consume span not exported")
	}
}

func TestCalculateTopicLag(t *testing.T) {
	const group = "trip-service"

	tests := []struct {
		name    string
		lags    kadm.DescribedGroupLags
		want    int64
		wantErr bool
	}{
		{
			name: "sums all healthy partitions",
			lags: kadm.DescribedGroupLags{
				group: {
					Group: group,
					Lag: kadm.GroupLag{
						testCommandsTopic: {
							0: {Topic: testCommandsTopic, Partition: 0, Lag: 3},
							1: {Topic: testCommandsTopic, Partition: 1, Lag: 7},
						},
					},
				},
			},
			want: 10,
		},
		{
			name:    "missing group",
			lags:    kadm.DescribedGroupLags{},
			wantErr: true,
		},
		{
			name: "group describe error",
			lags: kadm.DescribedGroupLags{
				group: {
					Group:       group,
					DescribeErr: errors.New("coordinator not available"),
				},
			},
			wantErr: true,
		},
		{
			name: "group fetch error",
			lags: kadm.DescribedGroupLags{
				group: {
					Group:    group,
					FetchErr: errors.New("offset fetch failed"),
				},
			},
			wantErr: true,
		},
		{
			name: "missing topic data",
			lags: kadm.DescribedGroupLags{
				group: {
					Group: group,
					Lag:   kadm.GroupLag{},
				},
			},
			wantErr: true,
		},
		{
			name: "partial partition error skips observation",
			lags: kadm.DescribedGroupLags{
				group: {
					Group: group,
					Lag: kadm.GroupLag{
						testCommandsTopic: {
							0: {Topic: testCommandsTopic, Partition: 0, Lag: 5},
							1: {Topic: testCommandsTopic, Partition: 1, Lag: -1, Err: errors.New("leader not available")},
						},
					},
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tripcommands.CalculateTopicLag(tt.lags, group, testCommandsTopic)
			if (err != nil) != tt.wantErr {
				t.Fatalf("CalculateTopicLag() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("CalculateTopicLag() = %d, want %d", got, tt.want)
			}
		})
	}
}
