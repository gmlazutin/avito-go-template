//go:build integration

package container_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/gmlazutin/avito-go-template/internal/config"
	"github.com/gmlazutin/avito-go-template/internal/container"
)

const commandCount = 4

func TestKafkaCommandToTripAndCompletionEvent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()

	cfg, err := config.Load()
	require(t, err)
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.BrokerBrokers...))
	require(t, err)
	t.Cleanup(client.Close)

	admin := kadm.NewClient(client)
	suffix := uuid.NewString()
	cfg.ConsumerGroup = "lab4-review-" + suffix
	cfg.TripCommandsTopic = "lab4-commands-" + suffix
	cfg.TripCommandsDLQTopic = "lab4-dlq-" + suffix
	cfg.TripEventsTopic = "lab4-events-" + suffix
	topics := []string{cfg.TripCommandsTopic, cfg.TripCommandsDLQTopic, cfg.TripEventsTopic}
	created, err := admin.CreateTopics(ctx, 1, 1, nil, topics...)
	require(t, err)
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_, _ = admin.DeleteGroups(cleanup, cfg.ConsumerGroup)
		response, err := admin.DeleteTopics(cleanup, topics...)
		if err == nil {
			err = response.Error()
		}
		if err != nil {
			t.Errorf("delete Kafka topics: %v", err)
		}
	})
	require(t, created.Error())

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	require(t, err)
	t.Cleanup(pool.Close)
	first, second, unused := uuid.New(), uuid.New(), uuid.New()
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := pool.Exec(cleanup, "DELETE FROM trips WHERE driver_id IN ($1,$2,$3)", first, second, unused); err != nil {
			t.Errorf("delete test trips: %v", err)
		}
	})
	cfg.HTTPAddr = freeAddress(t)
	cfg.GRPCAddr = "127.0.0.1:0"
	cfg.PositionCheckInterval = time.Hour
	app, err := container.New(ctx, cfg)
	require(t, err)
	appCtx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(appCtx) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("application shutdown: %v", err)
			}
		case <-time.After(cfg.ShutdownTimeout + time.Second):
			t.Error("application did not stop")
		}
	})

	id1, id2 := uuid.New(), uuid.New()
	sendCommand(t, ctx, client, cfg.TripCommandsTopic, first, tripCommand(t, id1, first))
	broken := []byte("{broken")
	sendCommand(t, ctx, client, cfg.TripCommandsTopic, first, broken)
	sendCommand(t, ctx, client, cfg.TripCommandsTopic, unused, tripCommand(t, id1, unused))
	sendCommand(t, ctx, client, cfg.TripCommandsTopic, second, tripCommand(t, id2, second))
	awaitOffsets(t, ctx, admin, cfg.ConsumerGroup, cfg.TripCommandsTopic)

	var createdTrip uuid.UUID
	require(t, pool.QueryRow(ctx, "SELECT t.id FROM trips t JOIN processed_commands c ON c.trip_id=t.id WHERE t.driver_id=$1 AND c.command_id=$2", first, id1).Scan(&createdTrip))
	var count int
	require(t, pool.QueryRow(ctx, "SELECT count(*) FROM trips WHERE driver_id IN ($1,$2,$3)", first, second, unused).Scan(&count))
	if count != 2 {
		t.Fatalf("expected two trips, got %d", count)
	}
	require(t, pool.QueryRow(ctx, "SELECT count(*) FROM processed_commands WHERE command_id IN ($1,$2)", id1, id2).Scan(&count))
	if count != 2 {
		t.Fatalf("expected two inbox rows, got %d", count)
	}

	dlq := readRecord(t, ctx, cfg.BrokerBrokers, cfg.TripCommandsDLQTopic)
	if !bytes.Equal(dlq.Value, broken) || string(dlq.Key) != first.String() || headers(dlq)["dlq.original_offset"] != "1" {
		t.Fatalf("unexpected DLQ message: %v", dlq)
	}
	finishTrip(t, ctx, cfg.HTTPAddr, createdTrip)
	event := readRecord(t, ctx, cfg.BrokerBrokers, cfg.TripEventsTopic)
	var body struct {
		TripID  uuid.UUID `json:"trip_id"`
		EventID uuid.UUID `json:"event_id"`
	}
	require(t, json.Unmarshal(event.Value, &body))
	if body.TripID != createdTrip || body.EventID == uuid.Nil || headers(event)["event_id"] != body.EventID.String() || string(event.Key) != createdTrip.String() {
		t.Fatalf("unexpected event: %+v", event)
	}
	if end, err := admin.ListEndOffsets(ctx, cfg.TripCommandsDLQTopic); err != nil {
		t.Fatal(err)
	} else if position, ok := end.Lookup(cfg.TripCommandsDLQTopic, 0); !ok || position.Offset != 1 {
		t.Fatalf("duplicate unexpectedly sent to DLQ: %v", end)
	}
}

func awaitOffsets(t *testing.T, ctx context.Context, admin *kadm.Client, group, topic string) {
	t.Helper()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		offsets, err := admin.FetchOffsets(ctx, group)
		if offset, ok := offsets.Lookup(topic, 0); err == nil && ok && offset.Err == nil && offset.At == commandCount {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for committed offsets: %v, %v", ctx.Err(), err)
		case <-ticker.C:
		}
	}
}

func readRecord(t *testing.T, ctx context.Context, brokers []string, topic string) *kgo.Record {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	require(t, err)
	defer client.Close()
	for ctx.Err() == nil {
		fetches := client.PollRecords(ctx, 1)
		if records := fetches.Records(); len(records) != 0 {
			return records[0]
		}
		if err := fetches.Err(); err != nil {
			t.Fatalf("read topic %s: %v", topic, err)
		}
	}
	t.Fatalf("read topic %s: %v", topic, ctx.Err())
	return nil
}

func finishTrip(t *testing.T, ctx context.Context, addr string, id uuid.UUID) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://%s/api/v1/trips/%s/finish", addr, id), nil)
	require(t, err)
	resp, err := http.DefaultClient.Do(req)
	require(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, err := io.ReadAll(resp.Body)
		require(t, err)
		t.Fatalf("finish: %d %s", resp.StatusCode, data)
	}
}

func tripCommand(t *testing.T, id, driver uuid.UUID) []byte {
	t.Helper()
	point := map[string]float64{"latitude": 0, "longitude": 0}
	body, err := json.Marshal(map[string]any{
		"command_id": id, "driver_id": driver, "user_id": uuid.New(), "price": 100,
		"issued_at": time.Now().UTC(), "start_point": point, "end_point": point,
	})
	require(t, err)
	return body
}

func sendCommand(t *testing.T, ctx context.Context, client *kgo.Client, topic string, driver uuid.UUID, value []byte) {
	t.Helper()
	require(t, client.ProduceSync(ctx, &kgo.Record{Topic: topic, Key: []byte(driver.String()), Value: value}).FirstErr())
}

func headers(record *kgo.Record) map[string]string {
	result := make(map[string]string, len(record.Headers))
	for _, header := range record.Headers {
		result[header.Key] = string(header.Value)
	}
	return result
}

func freeAddress(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	listener, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require(t, err)
	addr := listener.Addr().String()
	require(t, listener.Close())
	return addr
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
