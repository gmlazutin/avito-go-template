package container

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestShutdownBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		stop()
		shutdownErr := errors.New("shutdown failed")
		err := withinShutdownBudget(ctx, time.Second, func(ctx context.Context) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return shutdownErr
		})
		if !errors.Is(err, shutdownErr) {
			t.Fatalf("expected shutdown result, got %v", err)
		}
	})
}

func TestShutdownBudgetBoundsBlockedCleanup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		unblock := make(chan struct{})
		defer close(unblock)
		started := time.Now()
		err := withinShutdownBudget(t.Context(), time.Second, func(context.Context) error {
			<-unblock
			return nil
		})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != time.Second {
			t.Fatalf("shutdown returned %v after %v", err, time.Since(started))
		}
	})
}
