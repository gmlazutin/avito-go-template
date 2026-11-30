package telemetry

import (
	"context"
	"slices"
	"sync"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"

	"github.com/gmlazutin/avito-go-template/internal/infra/postgres"
)

type queryTracerKey struct{}

type PostgresTracer struct {
	*otelpgx.Tracer
	mu          sync.Mutex
	collections map[string]*otelpgx.Tracer
	newTracer   func(string) *otelpgx.Tracer
}

func NewPostgresTracer(opts ...otelpgx.Option) *PostgresTracer {
	opts = slices.Clone(opts)
	newTracer := func(collection string) *otelpgx.Tracer {
		collectionOpts := slices.Clone(opts)
		if collection != "" {
			attr := attribute.String("db.collection.name", collection)
			collectionOpts = append(collectionOpts, otelpgx.WithTracerAttributes(attr), otelpgx.WithMeterAttributes(attr))
		}
		return otelpgx.NewTracer(collectionOpts...)
	}
	return &PostgresTracer{
		Tracer:      newTracer(""),
		collections: make(map[string]*otelpgx.Tracer),
		newTracer:   newTracer,
	}
}

func (t *PostgresTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	selected := t.forCollection(postgres.Collection(ctx))
	ctx = selected.TraceQueryStart(ctx, conn, data)
	return context.WithValue(ctx, queryTracerKey{}, selected)
}

func (t *PostgresTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	selected, ok := ctx.Value(queryTracerKey{}).(*otelpgx.Tracer)
	if !ok {
		selected = t.Tracer
	}
	selected.TraceQueryEnd(ctx, conn, data)
}

func (t *PostgresTracer) forCollection(collection string) *otelpgx.Tracer {
	if collection == "" {
		return t.Tracer
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	selected, ok := t.collections[collection]
	if !ok {
		selected = t.newTracer(collection)
		t.collections[collection] = selected
	}
	return selected
}
