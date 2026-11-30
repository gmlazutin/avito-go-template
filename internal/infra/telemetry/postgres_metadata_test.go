package telemetry

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/gmlazutin/avito-go-template/internal/infra/postgres"
)

const collectionAttribute = attribute.Key("db.collection.name")

func TestPostgresExplicitMetadata(t *testing.T) {
	t.Parallel()
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := tp.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown traces: %v", err)
		}
		if err := mp.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown metrics: %v", err)
		}
	})
	opts := make([]otelpgx.Option, 3, 8)
	opts[0] = otelpgx.WithTracerProvider(tp)
	opts[1] = otelpgx.WithMeterProvider(mp)
	opts[2] = otelpgx.WithMetricOperationName(otelpgx.SQLOperationName)
	tracer := NewPostgresTracer(opts...)
	// The constructor must retain its own copy, even if the caller reuses the slice.
	opts[0] = otelpgx.WithTracerProvider(noop.NewTracerProvider())
	// A future table works without changing the tracer; absent metadata is not inferred.
	collections := []string{"trips", "trip_status_history", "trip_creation_idempotency", "future_table", ""}
	var wg sync.WaitGroup
	for _, collection := range collections {
		for _, fail := range []bool{false, true} {
			wg.Go(func() {
				ctx, parent := tp.Tracer("test").Start(context.Background(), "request")
				ctx = postgres.WithCollection(ctx, collection)
				// Deliberately different SQL: explicit metadata, not SQL parsing, determines the label.
				ctx = tracer.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
				var queryErr error
				if fail {
					queryErr = errors.New("database failure")
				}
				tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: queryErr})
				parent.End()
			})
		}
	}
	wg.Wait()
	for _, opt := range opts[len(opts):cap(opts)] {
		if opt != nil {
			t.Fatal("table attributes modified the caller's option backing array")
		}
	}
	counts := make(map[string]int)
	for _, span := range recorder.Ended() {
		if span.Name() == "request" {
			continue
		}
		attrs := attribute.NewSet(span.Attributes()...)
		value, _ := attrs.Value(collectionAttribute)
		counts[value.AsString()]++
		op, _ := attrs.Value("db.operation.name")
		if op.AsString() != "SELECT" {
			t.Errorf("unexpected operation %q", op.AsString())
		}
	}
	for _, collection := range collections {
		if counts[collection] != 2 {
			t.Errorf("collection %q: expected 2 query spans, got %d", collection, counts[collection])
		}
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	metricCounts := make(map[string]uint64)
	for _, scope := range data.ScopeMetrics {
		for _, item := range scope.Metrics {
			if item.Name != "db.client.operation.duration" {
				continue
			}
			histogram, ok := item.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("unexpected metric type %T", item.Data)
			}
			for _, point := range histogram.DataPoints {
				value, _ := point.Attributes.Value(collectionAttribute)
				metricCounts[value.AsString()] += point.Count
			}
		}
	}
	for _, collection := range collections {
		if metricCounts[collection] != 2 {
			t.Errorf("collection %q: expected 2 metric observations, got %d", collection, metricCounts[collection])
		}
	}
}

func TestCollectionQueryContext(t *testing.T) {
	t.Parallel()
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := postgres.WithCollection(parent, "first_table")
	second := postgres.WithCollection(first, "second_table")
	if postgres.Collection(parent) != "" || postgres.Collection(first) != "first_table" || postgres.Collection(second) != "second_table" {
		t.Fatal("query metadata leaked to parent or sibling context")
	}
	cancel()
	if !errors.Is(second.Err(), context.Canceled) {
		t.Fatal("metadata lost parent cancellation")
	}
}
