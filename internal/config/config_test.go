package config_test

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MichaelRayven/go-course/internal/config"
)

const (
	testServiceName    = "trip-service"
	testTransportGRPC  = "grpc"
	testTransportHTTP  = "http"
	errGreaterThanZero = "must be greater than zero"
)

func validEnv() map[string]string {
	return map[string]string{ //nolint:gosec // test fixture URL
		"HTTP_ADDR":                   ":8080",
		"GRPC_ADDR":                   ":9091",
		"LOG_LEVEL":                   "info",
		"SHUTDOWN_TIMEOUT":            "10s",
		"HTTP_READ_TIMEOUT":           "3s",
		"HTTP_READ_HEADER_TIMEOUT":    "3s",
		"HTTP_WRITE_TIMEOUT":          "5s",
		"HTTP_IDLE_TIMEOUT":           "10s",
		"DATABASE_URL":                "postgres://tripgo:tripgo@localhost:5432/tripgo?sslmode=disable",
		"DATABASE_MAX_CONNS":          "10",
		"DATABASE_MIN_CONNS":          "2",
		"DATABASE_MAX_CONN_LIFETIME":  "30m",
		"DATABASE_CONNECT_TIMEOUT":    "5s",
		"DATABASE_QUERY_TIMEOUT":      "3s",
		"OTEL_SERVICE_NAME":           testServiceName,
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://localhost:4318",
		"OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf",
		"OTEL_TRACES_SAMPLER":         "parentbased_always_on",
		"POSITION_CHECK_INTERVAL":     "30s",
		"POSITION_STALE_AFTER":        "60s",
		"POSITION_WORKERS":            "4",
		"POSITION_QUEUE_SIZE":         "100",
		"PUSH_TRANSPORT":              testTransportGRPC,
		"PUSH_HTTP_URL":               "http://localhost:8090",
		"PUSH_GRPC_ADDR":              "localhost:24905",
		"PUSH_REQUEST_TIMEOUT":        "1s",
		"BROKER_BROKERS":              "localhost:19092",
		"BROKER_PUBLISH_TIMEOUT":      "1s",
		"TRIP_EVENTS_TOPIC":           "trip.events.v1",
		"TRIP_COMMANDS_TOPIC":         "trip.commands.v1",
		"TRIP_COMMANDS_DLQ_TOPIC":     "trip.commands.v1.dlq",
		"CONSUMER_GROUP":              testServiceName,
	}
}

func assertValidConfig(t *testing.T, cfg config.Config) {
	t.Helper()
	if cfg.HTTP.Addr != ":8080" {
		t.Errorf("expected HTTP.Addr :8080, got %s", cfg.HTTP.Addr)
	}
	if cfg.GRPC.Addr != ":9091" {
		t.Errorf("expected GRPC.Addr :9091, got %s", cfg.GRPC.Addr)
	}
	if cfg.Positions.CheckInterval != 30*time.Second {
		t.Errorf("expected CheckInterval 30s, got %v", cfg.Positions.CheckInterval)
	}
	if cfg.Positions.StaleAfter != 60*time.Second {
		t.Errorf("expected StaleAfter 60s, got %v", cfg.Positions.StaleAfter)
	}
	if cfg.Positions.Workers != 4 {
		t.Errorf("expected Workers 4, got %d", cfg.Positions.Workers)
	}
	if cfg.Positions.QueueSize != 100 {
		t.Errorf("expected QueueSize 100, got %d", cfg.Positions.QueueSize)
	}
	if cfg.Push.Transport != testTransportGRPC {
		t.Errorf("expected Push.Transport grpc, got %q", cfg.Push.Transport)
	}
	if cfg.Push.GRPCAddr != "localhost:24905" {
		t.Errorf("expected Push.GRPCAddr localhost:24905, got %s", cfg.Push.GRPCAddr)
	}
	if cfg.Push.RequestTimeout != 1*time.Second {
		t.Errorf("expected Push.RequestTimeout 1s, got %v", cfg.Push.RequestTimeout)
	}
	wantBrokers := []string{"localhost:19092"}
	if !slices.Equal(cfg.Broker.Brokers, wantBrokers) {
		t.Errorf("expected Broker.Brokers %v, got %v", wantBrokers, cfg.Broker.Brokers)
	}
	if cfg.Broker.EventsTopic != "trip.events.v1" {
		t.Errorf("expected Broker.EventsTopic trip.events.v1, got %s", cfg.Broker.EventsTopic)
	}
	if cfg.Broker.CommandsTopic != "trip.commands.v1" {
		t.Errorf("expected Broker.CommandsTopic trip.commands.v1, got %s", cfg.Broker.CommandsTopic)
	}
	if cfg.Broker.CommandsDLQTopic != "trip.commands.v1.dlq" {
		t.Errorf("expected Broker.CommandsDLQTopic trip.commands.v1.dlq, got %s", cfg.Broker.CommandsDLQTopic)
	}
	if cfg.Broker.ConsumerGroup != testServiceName {
		t.Errorf("expected Broker.ConsumerGroup %s, got %s", testServiceName, cfg.Broker.ConsumerGroup)
	}
	if cfg.Broker.PublishTimeout != 1*time.Second {
		t.Errorf("expected Broker.PublishTimeout 1s, got %v", cfg.Broker.PublishTimeout)
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name        string
		modifyEnv   func(env map[string]string)
		wantErr     bool
		errContains string
		checkConfig func(t *testing.T, cfg config.Config)
	}{
		{
			name: "success with valid env",
			modifyEnv: func(env map[string]string) {
				// Используем валидный базовый набор
			},
			wantErr:     false,
			checkConfig: assertValidConfig,
		},
		{
			name: "success with http push transport",
			modifyEnv: func(env map[string]string) {
				env["PUSH_TRANSPORT"] = testTransportHTTP
				delete(env, "PUSH_GRPC_ADDR")
			},
			wantErr: false,
			checkConfig: func(t *testing.T, cfg config.Config) {
				if cfg.Push.Transport != testTransportHTTP {
					t.Errorf("expected Push.Transport http, got %q", cfg.Push.Transport)
				}
				if cfg.Push.URL != "http://localhost:8090" {
					t.Errorf("expected Push.URL http://localhost:8090, got %s", cfg.Push.URL)
				}
				if cfg.Push.GRPCAddr != "" {
					t.Errorf("expected empty Push.GRPCAddr, got %s", cfg.Push.GRPCAddr)
				}
			},
		},
		{
			name: "success with multiple brokers trimmed",
			modifyEnv: func(env map[string]string) {
				env["BROKER_BROKERS"] = " broker1:9092 , broker2:9092 "
			},
			wantErr: false,
			checkConfig: func(t *testing.T, cfg config.Config) {
				want := []string{"broker1:9092", "broker2:9092"}
				if !slices.Equal(cfg.Broker.Brokers, want) {
					t.Errorf("expected Broker.Brokers %v, got %v", want, cfg.Broker.Brokers)
				}
			},
		},
		{
			name: "missing POSITION_CHECK_INTERVAL",
			modifyEnv: func(env map[string]string) {
				delete(env, "POSITION_CHECK_INTERVAL")
			},
			wantErr:     true,
			errContains: "POSITION_CHECK_INTERVAL is required",
		},
		{
			name: "invalid duration format for POSITION_CHECK_INTERVAL",
			modifyEnv: func(env map[string]string) {
				env["POSITION_CHECK_INTERVAL"] = "thirty_seconds"
			},
			wantErr:     true,
			errContains: "must be a valid duration",
		},
		{
			name: "zero POSITION_CHECK_INTERVAL",
			modifyEnv: func(env map[string]string) {
				env["POSITION_CHECK_INTERVAL"] = "0s"
			},
			wantErr:     true,
			errContains: errGreaterThanZero,
		},
		{
			name: "negative POSITION_STALE_AFTER",
			modifyEnv: func(env map[string]string) {
				env["POSITION_STALE_AFTER"] = "-10s"
			},
			wantErr:     true,
			errContains: errGreaterThanZero,
		},
		{
			name: "zero POSITION_WORKERS",
			modifyEnv: func(env map[string]string) {
				env["POSITION_WORKERS"] = "0"
			},
			wantErr:     true,
			errContains: "POSITION_WORKERS must be greater than zero",
		},
		{
			name: "negative POSITION_WORKERS",
			modifyEnv: func(env map[string]string) {
				env["POSITION_WORKERS"] = "-2"
			},
			wantErr:     true,
			errContains: "POSITION_WORKERS must be greater than zero",
		},
		{
			name: "non-integer POSITION_WORKERS",
			modifyEnv: func(env map[string]string) {
				env["POSITION_WORKERS"] = "four"
			},
			wantErr:     true,
			errContains: "must be a valid integer",
		},
		{
			name: "zero POSITION_QUEUE_SIZE",
			modifyEnv: func(env map[string]string) {
				env["POSITION_QUEUE_SIZE"] = "0"
			},
			wantErr:     true,
			errContains: "POSITION_QUEUE_SIZE must be greater than zero",
		},
		{
			name: "default PUSH_TRANSPORT to grpc when unset",
			modifyEnv: func(env map[string]string) {
				delete(env, "PUSH_TRANSPORT")
			},
			wantErr: false,
			checkConfig: func(t *testing.T, cfg config.Config) {
				if cfg.Push.Transport != testTransportGRPC {
					t.Errorf("expected default Push.Transport grpc, got %q", cfg.Push.Transport)
				}
			},
		},
		{
			name: "normalize PUSH_TRANSPORT casing and spaces",
			modifyEnv: func(env map[string]string) {
				env["PUSH_TRANSPORT"] = " GRPC "
			},
			wantErr: false,
			checkConfig: func(t *testing.T, cfg config.Config) {
				if cfg.Push.Transport != testTransportGRPC {
					t.Errorf("expected normalized Push.Transport grpc, got %q", cfg.Push.Transport)
				}
			},
		},
		{
			name: "default BROKER_PUBLISH_TIMEOUT when unset",
			modifyEnv: func(env map[string]string) {
				delete(env, "BROKER_PUBLISH_TIMEOUT")
			},
			wantErr: false,
			checkConfig: func(t *testing.T, cfg config.Config) {
				if cfg.Broker.PublishTimeout != 1*time.Second {
					t.Errorf("expected default Broker.PublishTimeout 1s, got %v", cfg.Broker.PublishTimeout)
				}
			},
		},
		{
			name: "BROKER_PUBLISH_TIMEOUT must be less than HTTP_WRITE_TIMEOUT",
			modifyEnv: func(env map[string]string) {
				env["HTTP_WRITE_TIMEOUT"] = "5s"
				env["BROKER_PUBLISH_TIMEOUT"] = "5s"
			},
			wantErr:     true,
			errContains: "BROKER_PUBLISH_TIMEOUT",
		},
		{
			name: "zero BROKER_PUBLISH_TIMEOUT",
			modifyEnv: func(env map[string]string) {
				env["BROKER_PUBLISH_TIMEOUT"] = "0s"
			},
			wantErr:     true,
			errContains: errGreaterThanZero,
		},
		{
			name: "invalid PUSH_TRANSPORT",
			modifyEnv: func(env map[string]string) {
				env["PUSH_TRANSPORT"] = "websocket"
			},
			wantErr:     true,
			errContains: "PUSH_TRANSPORT must be one of",
		},
		{
			name: "missing PUSH_HTTP_URL when transport is http",
			modifyEnv: func(env map[string]string) {
				env["PUSH_TRANSPORT"] = testTransportHTTP
				delete(env, "PUSH_HTTP_URL")
			},
			wantErr:     true,
			errContains: "PUSH_HTTP_URL is required",
		},
		{
			name: "missing PUSH_GRPC_ADDR when transport is grpc",
			modifyEnv: func(env map[string]string) {
				env["PUSH_TRANSPORT"] = testTransportGRPC
				delete(env, "PUSH_GRPC_ADDR")
			},
			wantErr:     true,
			errContains: "PUSH_GRPC_ADDR is required",
		},
		{
			name: "zero PUSH_REQUEST_TIMEOUT",
			modifyEnv: func(env map[string]string) {
				env["PUSH_REQUEST_TIMEOUT"] = "0s"
			},
			wantErr:     true,
			errContains: errGreaterThanZero,
		},
		{
			name: "missing GRPC_ADDR",
			modifyEnv: func(env map[string]string) {
				delete(env, "GRPC_ADDR")
			},
			wantErr:     true,
			errContains: "GRPC_ADDR is required",
		},
		{
			name: "missing BROKER_BROKERS",
			modifyEnv: func(env map[string]string) {
				delete(env, "BROKER_BROKERS")
			},
			wantErr:     true,
			errContains: "BROKER_BROKERS is required",
		},
		{
			name: "BROKER_BROKERS with empty item",
			modifyEnv: func(env map[string]string) {
				env["BROKER_BROKERS"] = "localhost:19092,"
			},
			wantErr:     true,
			errContains: "BROKER_BROKERS contains an empty item",
		},
		{
			name: "missing TRIP_EVENTS_TOPIC",
			modifyEnv: func(env map[string]string) {
				delete(env, "TRIP_EVENTS_TOPIC")
			},
			wantErr:     true,
			errContains: "TRIP_EVENTS_TOPIC is required",
		},
		{
			name: "missing TRIP_COMMANDS_TOPIC",
			modifyEnv: func(env map[string]string) {
				delete(env, "TRIP_COMMANDS_TOPIC")
			},
			wantErr:     true,
			errContains: "TRIP_COMMANDS_TOPIC is required",
		},
		{
			name: "missing TRIP_COMMANDS_DLQ_TOPIC",
			modifyEnv: func(env map[string]string) {
				delete(env, "TRIP_COMMANDS_DLQ_TOPIC")
			},
			wantErr:     true,
			errContains: "TRIP_COMMANDS_DLQ_TOPIC is required",
		},
		{
			name: "missing CONSUMER_GROUP",
			modifyEnv: func(env map[string]string) {
				delete(env, "CONSUMER_GROUP")
			},
			wantErr:     true,
			errContains: "CONSUMER_GROUP is required",
		},
		{
			name: "invalid LOG_LEVEL",
			modifyEnv: func(env map[string]string) {
				env["LOG_LEVEL"] = "verbose"
			},
			wantErr:     true,
			errContains: "LOG_LEVEL must be one of debug, info, warn, error",
		},
		{
			name: "DATABASE_MIN_CONNS exceeds DATABASE_MAX_CONNS",
			modifyEnv: func(env map[string]string) {
				env["DATABASE_MAX_CONNS"] = "2"
				env["DATABASE_MIN_CONNS"] = "5"
			},
			wantErr:     true,
			errContains: "DATABASE_MIN_CONNS must not exceed DATABASE_MAX_CONNS",
		},
		{
			name: "invalid OTEL_EXPORTER_OTLP_PROTOCOL",
			modifyEnv: func(env map[string]string) {
				env["OTEL_EXPORTER_OTLP_PROTOCOL"] = testTransportGRPC
			},
			wantErr:     true,
			errContains: "must be http/protobuf",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			envCopy := maps.Clone(validEnv())
			tt.modifyEnv(envCopy)

			for k, v := range envCopy {
				t.Setenv(k, v)
			}
			// Для удаленных ключей явно сбрасываем переменную в пустую строку
			for k := range validEnv() {
				if _, ok := envCopy[k]; !ok {
					t.Setenv(k, "")
				}
			}

			cfg, err := config.Load()

			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}

			if tt.wantErr && tt.errContains != "" {
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("expected error to contain %q, got %q", tt.errContains, err.Error())
				}
			}

			if !tt.wantErr && tt.checkConfig != nil {
				tt.checkConfig(t, cfg)
			}
		})
	}
}
