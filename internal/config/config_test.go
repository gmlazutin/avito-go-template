package config_test

import (
	"os"
	"testing"
	"time"

	"github.com/gmlazutin/avito-go-template/internal/config"
)

func TestPositionConfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:5432/test")
	t.Setenv("PUSH_GRPC_ADDR", "localhost:9095")
	t.Setenv("BROKER_BROKERS", "localhost:19092")
	keys := []string{"POSITION_CHECK_INTERVAL", "POSITION_STALE_AFTER", "POSITION_WORKERS", "POSITION_QUEUE_SIZE", "POSITION_SCAN_BATCH_SIZE", "PUSH_REQUEST_TIMEOUT"}
	for _, key := range keys {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PositionCheckInterval != 30*time.Second || cfg.PositionStaleAfter != time.Minute || cfg.PositionWorkers != 4 || cfg.PositionQueueSize != 100 || cfg.PositionScanBatchSize != 100 || cfg.PushRequestTimeout != time.Second {
		t.Fatalf("unexpected position defaults: %+v", cfg)
	}
	for _, tc := range []struct{ key, value string }{
		{"POSITION_CHECK_INTERVAL", "0s"}, {"POSITION_STALE_AFTER", "-1s"}, {"POSITION_WORKERS", "0"}, {"POSITION_QUEUE_SIZE", "-1"}, {"POSITION_SCAN_BATCH_SIZE", "0"}, {"PUSH_REQUEST_TIMEOUT", "0s"}, {"PUSH_GRPC_ADDR", ""}, {"PUSH_GRPC_ADDR", "http://localhost"}, {"GRPC_ADDR", ":invalid"},
	} {
		t.Run(tc.key+"/"+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if _, err := config.Load(); err == nil {
				t.Fatalf("accepted %s=%q", tc.key, tc.value)
			}
		})
	}
}
