package config

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/go-playground/validator/v10"
)

type Config struct {
	BrokerRequestTimeout time.Duration `env:"BROKER_REQUEST_TIMEOUT" envDefault:"3s" validate:"gt=0"`
	BrokerBrokers        []string      `env:"BROKER_BROKERS" validate:"min=1,dive,hostname_port"`
	TripEventsTopic      string        `env:"TRIP_EVENTS_TOPIC" envDefault:"trip.events.v1" validate:"required"`
	TripCommandsTopic    string        `env:"TRIP_COMMANDS_TOPIC" envDefault:"trip.commands.v1" validate:"required"`
	TripCommandsDLQTopic string        `env:"TRIP_COMMANDS_DLQ_TOPIC" envDefault:"trip.commands.v1.dlq" validate:"required"`
	ConsumerGroup        string        `env:"CONSUMER_GROUP" envDefault:"trip-service" validate:"required"`

	PositionCheckInterval  time.Duration `env:"POSITION_CHECK_INTERVAL" envDefault:"30s" validate:"gt=0"`
	PositionStaleAfter     time.Duration `env:"POSITION_STALE_AFTER" envDefault:"60s" validate:"gt=0"`
	PositionWorkers        int           `env:"POSITION_WORKERS" envDefault:"4" validate:"gt=0"`
	PositionQueueSize      int           `env:"POSITION_QUEUE_SIZE" envDefault:"100" validate:"gt=0"`
	PositionScanBatchSize  int           `env:"POSITION_SCAN_BATCH_SIZE" envDefault:"100" validate:"gt=0"`
	PushGRPCAddr           string        `env:"PUSH_GRPC_ADDR" validate:"required,hostname_port"`
	GRPCAddr               string        `env:"GRPC_ADDR" envDefault:":9091" validate:"hostname_port"`
	PushRequestTimeout     time.Duration `env:"PUSH_REQUEST_TIMEOUT" envDefault:"1s" validate:"gt=0"`
	HTTPAddr               string        `env:"HTTP_ADDR" envDefault:":8080" validate:"hostname_port"`
	HTTPReadTimeout        time.Duration `env:"HTTP_READ_TIMEOUT" envDefault:"10s" validate:"gt=0"`
	HTTPReadHeaderTimeout  time.Duration `env:"HTTP_READ_HEADER_TIMEOUT" envDefault:"5s" validate:"gt=0"`
	HTTPWriteTimeout       time.Duration `env:"HTTP_WRITE_TIMEOUT" envDefault:"15s" validate:"gt=0"`
	HTTPIdleTimeout        time.Duration `env:"HTTP_IDLE_TIMEOUT" envDefault:"60s" validate:"gt=0"`
	LogLevel               slog.Level    `env:"LOG_LEVEL" envDefault:"info"`
	ShutdownTimeout        time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"10s" validate:"gt=0"`
	DatabaseURL            string        `env:"DATABASE_URL" validate:"required,url"`
	DatabaseMaxConns       int32         `env:"DATABASE_MAX_CONNS" envDefault:"10" validate:"gt=0"`
	DatabaseMinConns       int32         `env:"DATABASE_MIN_CONNS" envDefault:"2" validate:"gte=0"`
	DatabaseMaxLifetime    time.Duration `env:"DATABASE_MAX_CONN_LIFETIME" envDefault:"30m" validate:"gt=0"`
	DatabaseConnectTimeout time.Duration `env:"DATABASE_CONNECT_TIMEOUT" envDefault:"5s" validate:"gt=0"`
	DatabaseQueryTimeout   time.Duration `env:"DATABASE_QUERY_TIMEOUT" envDefault:"3s" validate:"gt=0"`
	OTelServiceName        string        `env:"OTEL_SERVICE_NAME" envDefault:"trip-service" validate:"required"`
	OTelProtocol           string        `env:"OTEL_EXPORTER_OTLP_PROTOCOL" envDefault:"http/protobuf" validate:"oneof=http/protobuf grpc"`
	OTelTracesSampler      string        `env:"OTEL_TRACES_SAMPLER" envDefault:"parentbased_always_on" validate:"oneof=always_on always_off parentbased_always_on parentbased_always_off"`
}

func Load() (*Config, error) {
	cfg, err := env.ParseAsWithOptions[Config](env.Options{
		SetDefaultsForZeroValuesOnly: true,
		UseFieldNameByDefault:        false,
	})
	if err != nil {
		return nil, fmt.Errorf("load config from environment: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("validate config: %w", err)
	}
	return &cfg, nil
}

func (cfg Config) validate() error {
	if err := validator.New().Struct(cfg); err != nil {
		return fmt.Errorf("validate config fields: %w", err)
	}
	if cfg.TripCommandsTopic == cfg.TripCommandsDLQTopic || cfg.TripCommandsTopic == cfg.TripEventsTopic || cfg.TripCommandsDLQTopic == cfg.TripEventsTopic {
		return fmt.Errorf("broker topics must be distinct")
	}
	if cfg.DatabaseMinConns > cfg.DatabaseMaxConns {
		return fmt.Errorf("DATABASE_MIN_CONNS must not exceed DATABASE_MAX_CONNS")
	}
	return nil
}
