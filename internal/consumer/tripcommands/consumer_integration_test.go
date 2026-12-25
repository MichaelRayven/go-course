//go:build integration

package tripcommands_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/propagation"

	"github.com/MichaelRayven/go-course/internal/consumer/tripcommands"
	"github.com/MichaelRayven/go-course/internal/infra/kafka"
	"github.com/MichaelRayven/go-course/internal/infra/postgres/transaction"
	commandrepo "github.com/MichaelRayven/go-course/internal/repository/command"
	triprepo "github.com/MichaelRayven/go-course/internal/repository/trip"
	createuc "github.com/MichaelRayven/go-course/internal/usecase/trip/create"
)

type noopCounter struct{}

func (noopCounter) Inc(context.Context) {}

func TestConsumerEndToEndWithKafkaAndPostgres(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Fatal("DATABASE_URL is not set: run `tripgoctl environment start` and `make test-integration`")
	}
	brokersRaw := os.Getenv("BROKER_BROKERS")
	if brokersRaw == "" {
		t.Fatal("BROKER_BROKERS is not set: run `tripgoctl environment start` and `make test-integration`")
	}
	brokers := strings.Split(brokersRaw, ",")
	for i := range brokers {
		brokers[i] = strings.TrimSpace(brokers[i])
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	t.Cleanup(pool.Close)

	suffix := uuid.NewString()[:8]
	commandsTopic := "trip.commands.it." + suffix
	dlqTopic := commandsTopic + ".dlq"
	group := "trip-service-it-" + suffix

	createTestTopics(t, ctx, brokers, commandsTopic, dlqTopic)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := func() time.Time { return time.Now().UTC() }

	txMgr := transaction.NewTransactionManager(pool, 5*time.Second)
	tripRepo := triprepo.New(pool, 5*time.Second)
	cmdRepo := commandrepo.New(pool, 5*time.Second)
	creator := createuc.New(tripRepo, txMgr, noopCounter{}, logger, now)

	producer, err := kafka.NewProducer(brokers, 5*time.Second, nil, nil, propagation.TraceContext{})
	if err != nil {
		t.Fatalf("kafka.NewProducer: %v", err)
	}
	t.Cleanup(producer.Close)

	proc := tripcommands.NewProcessor(creator, cmdRepo, txMgr, now)
	consumer, err := tripcommands.New(
		tripcommands.Config{
			Brokers:       brokers,
			Topic:         commandsTopic,
			DLQTopic:      dlqTopic,
			Group:         group,
			CommitTimeout: 5 * time.Second,
		},
		proc,
		producer,
		nil,
		nil,
		propagation.TraceContext{},
		logger,
		now,
	)
	if err != nil {
		t.Fatalf("tripcommands.New: %v", err)
	}

	consumer.Start(ctx)
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = consumer.Stop(stopCtx)
	})

	cmdID := uuid.New()
	userID := uuid.New()
	driverID := uuid.New()

	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM trips WHERE driver_id = $1", driverID)
	})

	// 1. Valid command -> creates trip and records command_id in processed_commands.
	payload, err := json.Marshal(map[string]any{
		"command_id":  cmdID.String(),
		"user_id":     userID.String(),
		"driver_id":   driverID.String(),
		"start_point": map[string]float64{"latitude": 59.9398, "longitude": 30.3146},
		"end_point":   map[string]float64{"latitude": 59.9290, "longitude": 30.3626},
		"price":       1450,
		"issued_at":   time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("marshal command: %v", err)
	}

	if err := producer.Publish(ctx, commandsTopic, []byte(driverID.String()), payload, []kgo.RecordHeader{
		{Key: "content-type", Value: []byte("application/json")},
	}); err != nil {
		t.Fatalf("publish valid command: %v", err)
	}

	waitUntil(t, 15*time.Second, func() bool {
		exists, checkErr := cmdRepo.Exists(ctx, cmdID)
		return checkErr == nil && exists
	}, "command_id to appear in processed_commands")

	var tripCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM trips WHERE driver_id = $1", driverID).Scan(&tripCount); err != nil {
		t.Fatalf("count trips: %v", err)
	}
	if tripCount != 1 {
		t.Fatalf("expected 1 trip in DB, got %d", tripCount)
	}

	// 2. Duplicate command_id + broken message -> duplicate ignored, broken goes to DLQ.
	if err := producer.Publish(ctx, commandsTopic, []byte(driverID.String()), payload, nil); err != nil {
		t.Fatalf("publish duplicate command: %v", err)
	}
	if err := producer.Publish(ctx, commandsTopic, []byte("broken-key"), []byte(`{invalid-json`), nil); err != nil {
		t.Fatalf("publish broken message: %v", err)
	}

	dlqReader, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.ConsumeTopics(dlqTopic),
	)
	if err != nil {
		t.Fatalf("create dlq reader: %v", err)
	}
	t.Cleanup(dlqReader.Close)

	pollCtx, cancelPoll := context.WithTimeout(ctx, 15*time.Second)
	defer cancelPoll()

	fetches := dlqReader.PollRecords(pollCtx, 1)
	if fetches.Err() != nil {
		t.Fatalf("poll DLQ: %v", fetches.Err())
	}
	records := fetches.Records()
	if len(records) != 1 {
		t.Fatalf("expected 1 DLQ record, got %d", len(records))
	}

	hdrs := make(map[string]string, len(records[0].Headers))
	for _, h := range records[0].Headers {
		hdrs[h.Key] = string(h.Value)
	}
	if hdrs["dlq.reason"] != "invalid_json" || hdrs["dlq.original_topic"] != commandsTopic {
		t.Errorf("unexpected DLQ headers: %+v", hdrs)
	}

	if err := pool.QueryRow(ctx, "SELECT count(*) FROM trips WHERE driver_id = $1", driverID).Scan(&tripCount); err != nil {
		t.Fatalf("recount trips: %v", err)
	}
	if tripCount != 1 {
		t.Fatalf("duplicate command created extra trip: count = %d", tripCount)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", desc)
		}
		<-ticker.C
	}
}

func createTestTopics(t *testing.T, ctx context.Context, brokers []string, topics ...string) {
	t.Helper()

	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatalf("create admin kafka client: %v", err)
	}
	defer cl.Close()

	adm := kadm.NewClient(cl)
	createCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	resp, err := adm.CreateTopics(createCtx, 1, 1, nil, topics...)
	if err != nil {
		t.Fatalf("create test topics %v: %v", topics, err)
	}
	if err := resp.Error(); err != nil {
		t.Fatalf("create test topics response %v: %v", topics, err)
	}

	t.Cleanup(func() {
		delCl, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
		if err != nil {
			return
		}
		defer delCl.Close()

		delCtx, cancelDel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelDel()
		_, _ = kadm.NewClient(delCl).DeleteTopics(delCtx, topics...)
	})
}
