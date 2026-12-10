package container

import (
	"context"
	"log/slog"

	"github.com/gmlazutin/avito-go-template/internal/config"
	"github.com/gmlazutin/avito-go-template/internal/consumer/tripcommands"
	"github.com/gmlazutin/avito-go-template/internal/infra/kafka"
	"github.com/gmlazutin/avito-go-template/internal/infra/telemetry"
	triprepository "github.com/gmlazutin/avito-go-template/internal/repository/trip"
	tripcreate "github.com/gmlazutin/avito-go-template/internal/usecase/trip/create"
)

func newKafka(cfg *config.Config, providers *telemetry.Providers, logger *slog.Logger, repository *triprepository.Repository, create *tripcreate.UseCase) (*kafka.Publisher, *kafka.Consumer, *telemetry.KafkaMetrics, error) {
	metrics, err := telemetry.NewKafkaMetrics(providers.MeterProvider())
	if err != nil {
		return nil, nil, nil, err
	}
	tracer := providers.TracerProvider().Tracer("trip-service/kafka")
	publisher, err := kafka.NewPublisher(cfg.BrokerBrokers, cfg.BrokerRequestTimeout, tracer, metrics)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := metrics.ObserveLag(func(ctx context.Context) (int64, error) {
		lag, err := publisher.GroupLag(ctx, cfg.ConsumerGroup, cfg.TripCommandsTopic)
		if err != nil && ctx.Err() == nil {
			logger.DebugContext(ctx, "read Kafka consumer lag failed", "error", err)
		}
		return lag, err
	}); err != nil {
		publisher.Close()
		return nil, nil, nil, err
	}
	command := tripcreate.NewCommand(create, repository)
	handler := tripcommands.New(command, publisher, metrics, logger, cfg.TripCommandsDLQTopic, cfg.DatabaseQueryTimeout)
	consumer, err := kafka.NewConsumer(cfg.BrokerBrokers, cfg.TripCommandsTopic, cfg.ConsumerGroup, cfg.BrokerRequestTimeout, handler, logger, tracer)
	if err != nil {
		publisher.Close()
		return nil, nil, nil, err
	}
	return publisher, consumer, metrics, nil
}
