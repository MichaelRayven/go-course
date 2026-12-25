package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"

	"github.com/MichaelRayven/go-course/internal/config"
	"github.com/MichaelRayven/go-course/internal/consumer/tripcommands"
	"github.com/MichaelRayven/go-course/internal/gateway/events"
	"github.com/MichaelRayven/go-course/internal/gateway/push"
	grpcserver "github.com/MichaelRayven/go-course/internal/grpc/server"
	tripgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip"
	creategrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/create"
	finishgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/finish"
	getgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/get"
	createposgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/position/create"
	listposgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/position/list"
	"github.com/MichaelRayven/go-course/internal/http/health"
	"github.com/MichaelRayven/go-course/internal/http/router"
	createhttp "github.com/MichaelRayven/go-course/internal/http/trip/create"
	finishhttp "github.com/MichaelRayven/go-course/internal/http/trip/finish"
	gethttp "github.com/MichaelRayven/go-course/internal/http/trip/get"
	createposhttp "github.com/MichaelRayven/go-course/internal/http/trip/position/create"
	listposhttp "github.com/MichaelRayven/go-course/internal/http/trip/position/list"
	"github.com/MichaelRayven/go-course/internal/infra/kafka"
	"github.com/MichaelRayven/go-course/internal/infra/postgres"
	"github.com/MichaelRayven/go-course/internal/infra/postgres/transaction"
	"github.com/MichaelRayven/go-course/internal/infra/telemetry"
	commandrepo "github.com/MichaelRayven/go-course/internal/repository/command"
	triprepo "github.com/MichaelRayven/go-course/internal/repository/trip"
	createuc "github.com/MichaelRayven/go-course/internal/usecase/trip/create"
	finishuc "github.com/MichaelRayven/go-course/internal/usecase/trip/finish"
	getuc "github.com/MichaelRayven/go-course/internal/usecase/trip/get"
	createposuc "github.com/MichaelRayven/go-course/internal/usecase/trip/position/create"
	listposuc "github.com/MichaelRayven/go-course/internal/usecase/trip/position/list"
	positions "github.com/MichaelRayven/go-course/internal/worker/positions"
)

type pushGateway interface {
	SendPositionRequest(ctx context.Context, recipientID, tripID uuid.UUID) error
	Close() error
}

type Container struct {
	Server           *http.Server
	GRPCServer       *grpc.Server
	Logger           *slog.Logger
	Scanner          *positions.Scanner
	PositionsPool    *positions.Pool
	Queue            *positions.Queue
	PushGateway      pushGateway
	KafkaProducer    *kafka.Producer
	CommandsConsumer *tripcommands.Consumer
	pool             *pgxpool.Pool
	telemetry        *telemetry.Telemetry
	closeOnce        sync.Once
}

func New(ctx context.Context, cfg config.Config) (*Container, error) {
	logger := telemetry.NewLogger(os.Stdout, cfg.LogLevel, cfg.Telemetry.ServiceName)

	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: cfg.Telemetry.ServiceName}, logger)
	if err != nil {
		return nil, fmt.Errorf("set up telemetry: %w", err)
	}

	pool, err := newPool(ctx, cfg.Database, tel)
	if err != nil {
		return nil, errors.Join(err, tel.Shutdown(context.WithoutCancel(ctx)))
	}

	transactionManager := transaction.NewTransactionManager(pool, cfg.Database.QueryTimeout)
	tripRepository := triprepo.New(pool, cfg.Database.QueryTimeout)
	now := func() time.Time { return time.Now().UTC() }

	tripsCreated, err := telemetry.NewCounter(tel.MeterProvider, "tripgo.trips.created", "Trips created.")
	if err != nil {
		return nil, closeAll(ctx, err, pool, tel)
	}
	tripsCompleted, err := telemetry.NewCounter(tel.MeterProvider, "tripgo.trips.completed", "Trips completed.")
	if err != nil {
		return nil, closeAll(ctx, err, pool, tel)
	}
	positionsSaved, err := telemetry.NewCounter(tel.MeterProvider, "tripgo.positions.saved", "Positions saved.")
	if err != nil {
		return nil, closeAll(ctx, err, pool, tel)
	}

	pushGateway, err := newPushGateway(cfg.Push, tel, logger)
	if err != nil {
		return nil, closeAll(ctx, fmt.Errorf("create push gateway: %w", err), pool, tel)
	}

	queue, err := positions.NewQueue(cfg.Positions.QueueSize, tel.MeterProvider)
	if err != nil {
		return nil, closeAll(ctx, fmt.Errorf("create positions queue: %w", err), pool, tel)
	}

	positionsPool, err := positions.NewPool(
		cfg.Positions.Workers,
		cfg.Push.RequestTimeout,
		queue,
		pushGateway,
		tel.TracerProvider,
		tel.MeterProvider,
		logger,
	)
	if err != nil {
		return nil, closeAll(ctx, fmt.Errorf("create positions pool: %w", err), pool, tel)
	}

	ticker := positions.NewRealTicker(cfg.Positions.CheckInterval)
	scanner, err := positions.NewScanner(
		tripRepository,
		queue,
		cfg.Positions.StaleAfter,
		ticker,
		tel.TracerProvider,
		logger,
		now,
	)
	if err != nil {
		return nil, closeAll(ctx, fmt.Errorf("create positions scanner: %w", err), pool, tel)
	}

	kafkaProducer, err := kafka.NewProducer(
		cfg.Broker.Brokers,
		cfg.Broker.PublishTimeout,
		tel.TracerProvider,
		tel.MeterProvider,
		tel.Propagator,
	)
	if err != nil {
		return nil, closeAll(ctx, fmt.Errorf("create kafka producer: %w", err), pool, tel)
	}

	eventPublisher, err := events.NewPublisher(kafkaProducer, cfg.Broker.EventsTopic, tel.MeterProvider, now)
	if err != nil {
		kafkaProducer.Close()
		return nil, closeAll(ctx, fmt.Errorf("create event publisher: %w", err), pool, tel)
	}

	createTripUC := createuc.New(tripRepository, transactionManager, tripsCreated, logger, now)
	getTripUC := getuc.New(tripRepository)
	finishTripUC := finishuc.New(tripRepository, transactionManager, tripsCompleted, eventPublisher, logger, now)
	createPositionUC := createposuc.New(tripRepository, transactionManager, queue, positionsSaved, logger, now)
	listPositionsUC := listposuc.New(tripRepository)

	handler, err := router.New(router.Handlers{
		Create:         createhttp.New(createTripUC, logger),
		Get:            gethttp.New(getTripUC, logger),
		Finish:         finishhttp.New(finishTripUC, logger),
		Health:         health.New(pool, cfg.Database.QueryTimeout),
		CreatePosition: createposhttp.New(createPositionUC, logger),
		ListPositions:  listposhttp.New(listPositionsUC, logger),
	}, router.Observability{
		TracerProvider: tel.TracerProvider,
		MeterProvider:  tel.MeterProvider,
		Propagator:     tel.Propagator,
	}, logger)
	if err != nil {
		kafkaProducer.Close()
		return nil, closeAll(ctx, fmt.Errorf("build router: %w", err), pool, tel)
	}

	grpcSrv, err := grpcserver.New(
		tripgrpc.NewServer(tripgrpc.Handlers{
			Create:         creategrpc.New(createTripUC),
			Get:            getgrpc.New(getTripUC),
			Finish:         finishgrpc.New(finishTripUC),
			CreatePosition: createposgrpc.New(createPositionUC),
			ListPositions:  listposgrpc.New(listPositionsUC),
		}),
		grpcserver.Observability{
			TracerProvider: tel.TracerProvider,
			MeterProvider:  tel.MeterProvider,
			Propagator:     tel.Propagator,
		},
		logger,
	)
	if err != nil {
		kafkaProducer.Close()
		return nil, closeAll(ctx, fmt.Errorf("build gRPC server: %w", err), pool, tel)
	}

	commandRepo := commandrepo.New(pool, cfg.Database.QueryTimeout)
	commandProcessor := tripcommands.NewProcessor(createTripUC, commandRepo, transactionManager, now)
	commandsConsumer, err := tripcommands.New(
		tripcommands.Config{
			Brokers:       cfg.Broker.Brokers,
			Topic:         cfg.Broker.CommandsTopic,
			DLQTopic:      cfg.Broker.CommandsDLQTopic,
			Group:         cfg.Broker.ConsumerGroup,
			CommitTimeout: cfg.Broker.PublishTimeout,
		},
		commandProcessor,
		kafkaProducer,
		tel.TracerProvider,
		tel.MeterProvider,
		tel.Propagator,
		logger,
		now,
	)
	if err != nil {
		kafkaProducer.Close()
		return nil, closeAll(ctx, fmt.Errorf("create trip commands consumer: %w", err), pool, tel)
	}

	server := &http.Server{
		Addr:              cfg.HTTP.Addr,
		Handler:           handler,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
	}

	return &Container{
		Server:           server,
		GRPCServer:       grpcSrv,
		Logger:           logger,
		Scanner:          scanner,
		PositionsPool:    positionsPool,
		Queue:            queue,
		PushGateway:      pushGateway,
		KafkaProducer:    kafkaProducer,
		CommandsConsumer: commandsConsumer,
		pool:             pool,
		telemetry:        tel,
	}, nil
}

// newPool creates the pgx pool with query tracing, and checks that the database answers.
func newPool(ctx context.Context, cfg config.DatabaseConfig, tel *telemetry.Telemetry) (*pgxpool.Pool, error) {
	poolConfig, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("parse PostgreSQL pool config: %w", err)
	}
	poolConfig.MaxConns = cfg.MaxConns
	poolConfig.MinConns = cfg.MinConns
	poolConfig.MaxConnLifetime = cfg.MaxConnLifetime
	poolConfig.ConnConfig.ConnectTimeout = cfg.ConnectTimeout

	tracer, err := postgres.NewQueryTracer(tel.TracerProvider, tel.MeterProvider)
	if err != nil {
		return nil, fmt.Errorf("create query tracer: %w", err)
	}
	poolConfig.ConnConfig.Tracer = tracer

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create PostgreSQL pool: %w", err)
	}

	pingCtx, cancelPing := context.WithTimeout(ctx, cfg.QueryTimeout)
	defer cancelPing()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping PostgreSQL: %w", err)
	}

	return pool, nil
}

func (c *Container) Close(ctx context.Context) error {
	var errs []error
	c.closeOnce.Do(func() {
		if c.CommandsConsumer != nil {
			if err := c.CommandsConsumer.Stop(ctx); err != nil {
				if c.Logger != nil {
					c.Logger.Error("trip commands consumer stop failed", "error", err)
				}
				errs = append(errs, err)
			}
		}
		if c.Scanner != nil {
			c.Scanner.Stop()
			if c.Logger != nil {
				c.Logger.Info("positions scanner stopped")
			}
		}
		if c.PositionsPool != nil {
			if err := c.PositionsPool.Stop(ctx); err != nil {
				if c.Logger != nil {
					c.Logger.Error("positions worker pool drain failed", "error", err)
				}
				errs = append(errs, fmt.Errorf("stop positions worker pool: %w", err))
			} else if c.Logger != nil {
				c.Logger.Info("positions worker pool stopped")
			}
		}
		if c.KafkaProducer != nil {
			c.KafkaProducer.Close()
		}
		if c.PushGateway != nil {
			if err := c.PushGateway.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close push gateway: %w", err))
			}
		}
		if err := ClosePool(ctx, c.pool); err != nil {
			errs = append(errs, err)
		}
		if c.telemetry != nil {
			if err := c.telemetry.Shutdown(ctx); err != nil {
				errs = append(errs, fmt.Errorf("shutdown telemetry: %w", err))
			}
		}
	})
	return errors.Join(errs...)
}

// ClosePool closes the PostgreSQL pool within the provided context budget.
func ClosePool(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return nil
	}
	poolClosed := make(chan struct{})
	go func() {
		pool.Close()
		close(poolClosed)
	}()
	select {
	case <-poolClosed:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("close database pool: %w", ctx.Err())
	}
}

func newPushGateway(cfg config.PushConfig, tel *telemetry.Telemetry, logger *slog.Logger) (pushGateway, error) {
	switch cfg.Transport {
	case "http":
		httpClient := &http.Client{Timeout: cfg.RequestTimeout}
		return push.New(httpClient, cfg.URL, tel.TracerProvider, tel.MeterProvider, tel.Propagator)
	case "grpc", "":
		return push.NewGRPC(cfg.GRPCAddr, cfg.RequestTimeout, tel.TracerProvider, tel.MeterProvider, tel.Propagator, logger)
	default:
		return nil, fmt.Errorf("unsupported push transport: %q", cfg.Transport)
	}
}

func closeAll(ctx context.Context, err error, pool *pgxpool.Pool, tel *telemetry.Telemetry) error {
	pool.Close()
	return errors.Join(err, tel.Shutdown(context.WithoutCancel(ctx)))
}
