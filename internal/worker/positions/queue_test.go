package positions_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/goleak"

	"github.com/gmlazutin/avito-go-template/internal/model"
	"github.com/gmlazutin/avito-go-template/internal/worker/positions"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }
func taskAt(offset time.Duration) model.StaleTrip {
	return model.StaleTrip{TripID: uuid.New(), DriverID: uuid.New(), StaleSince: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).Add(offset)}
}

func queue(t *testing.T, capacity int) *positions.Queue {
	t.Helper()
	q, err := positions.NewQueue(capacity)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestPriorityAndEviction(t *testing.T) {
	t.Parallel()
	q := queue(t, 2)
	fresh, old, oldest := taskAt(0), taskAt(-time.Hour), taskAt(-2*time.Hour)
	q.Enqueue(positions.Task{Trip: fresh})
	q.Enqueue(positions.Task{Trip: old})
	result := q.Enqueue(positions.Task{Trip: oldest})
	if result.Status != positions.Queued || result.Evicted == nil || result.Evicted.Trip.TripID != fresh.TripID {
		t.Fatalf("wrong eviction: %+v", result)
	}
	if q.Enqueue(positions.Task{Trip: fresh}).Status != positions.Dropped {
		t.Fatal("fresh task should be dropped")
	}
	if q.Enqueue(positions.Task{Trip: old}).Status != positions.Duplicate {
		t.Fatal("duplicate")
	}
	q.Close()
	for _, want := range []uuid.UUID{oldest.TripID, old.TripID} {
		task, ok := q.Next()
		if !ok || task.Trip.TripID != want {
			t.Fatalf("unexpected order: %+v", task)
		}
		q.Done(task)
	}
	if _, ok := q.Next(); ok {
		t.Fatal("closed queue did not drain")
	}
	if q.Enqueue(positions.Task{Trip: fresh}).Status != positions.Closed {
		t.Fatal("accepted after close")
	}
}

func TestCancelAndOldCompletion(t *testing.T) {
	t.Parallel()
	q := queue(t, 1)
	trip := taskAt(0)
	q.Enqueue(positions.Task{Trip: trip})
	if !q.Cancel(trip.TripID) || q.Len() != 0 {
		t.Fatal("cancel did not free capacity")
	}
	q.Enqueue(positions.Task{Trip: trip})
	old, _ := q.Next()
	if q.Cancel(trip.TripID) {
		t.Fatal("in-flight request must remain registered")
	}
	if q.Enqueue(positions.Task{Trip: trip}).Status != positions.Duplicate {
		t.Fatal("in-flight duplicate")
	}
	q.Done(old)
	q.Enqueue(positions.Task{Trip: trip})
	current, _ := q.Next()
	q.Done(old)
	if q.Enqueue(positions.Task{Trip: trip}).Status != positions.Duplicate {
		t.Fatal("old completion removed new task")
	}
	q.Done(current)
	q.Close()
}

func TestWakeAndAbort(t *testing.T) {
	t.Parallel()
	q := queue(t, 1)
	done := make(chan bool, 1)
	go func() { _, ok := q.Next(); done <- ok }()
	q.Close()
	if <-done {
		t.Fatal("closed empty queue returned work")
	}
	q = queue(t, 1)
	q.Enqueue(positions.Task{Trip: taskAt(0)})
	q.Abort()
	if q.Len() != 0 {
		t.Fatal("abort did not clear queue")
	}
	if _, ok := q.Next(); ok {
		t.Fatal("aborted queue returned work")
	}
	if _, err := positions.NewQueue(0); err == nil {
		t.Fatal("zero capacity")
	}
}

func TestConcurrentQueue(t *testing.T) {
	t.Parallel()
	q := queue(t, 20)
	var producers sync.WaitGroup
	for range 20 {
		trip := taskAt(0)
		for range 5 {
			producers.Go(func() { q.Enqueue(positions.Task{Trip: trip}) })
		}
	}
	producers.Wait()
	if q.Len() != 20 {
		t.Fatalf("deduplication failed: %d", q.Len())
	}
	var count atomic.Int32
	var consumers sync.WaitGroup
	for range 4 {
		consumers.Go(func() {
			for {
				task, ok := q.Next()
				if !ok {
					return
				}
				count.Add(1)
				q.Done(task)
			}
		})
	}
	q.Close()
	consumers.Wait()
	if count.Load() != 20 {
		t.Fatalf("processed %d", count.Load())
	}
}

func TestTieOrder(t *testing.T) {
	t.Parallel()
	q := queue(t, 2)
	a, b := taskAt(0), taskAt(0)
	a.TripID = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	b.TripID = uuid.MustParse("00000000-0000-0000-0000-000000000002")
	q.Enqueue(positions.Task{Trip: b})
	q.Enqueue(positions.Task{Trip: a})
	q.Close()
	first, _ := q.Next()
	if first.Trip.TripID != a.TripID {
		t.Fatal("non-deterministic tie order")
	}
}
