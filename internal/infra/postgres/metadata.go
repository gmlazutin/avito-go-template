package postgres

import "context"

type collectionContextKey struct{}

func WithCollection(ctx context.Context, collection string) context.Context {
	return context.WithValue(ctx, collectionContextKey{}, collection)
}

func Collection(ctx context.Context) string {
	collection, _ := ctx.Value(collectionContextKey{}).(string)
	return collection
}
