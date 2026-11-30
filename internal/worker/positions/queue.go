package positions

import (
	"bytes"
	"container/heap"
	"fmt"
	"sync"

	"github.com/google/uuid"

	"github.com/gmlazutin/avito-go-template/internal/model"
)

type EnqueueStatus string

const (
	Queued    EnqueueStatus = "queued"
	Duplicate EnqueueStatus = "duplicate"
	Dropped   EnqueueStatus = "dropped"
	Closed    EnqueueStatus = "closed"
)

// Task is a value copy; modifying it cannot mutate the queue.
type (
	Task struct {
		Trip  model.StaleTrip
		Token uint64
	}
	EnqueueResult struct {
		Status  EnqueueStatus
		Evicted *Task
	}
	entry struct {
		task  Task
		index int
	}
	taskHeap []*entry
)

func (h taskHeap) Len() int           { return len(h) }
func (h taskHeap) Less(i, j int) bool { return precedes(h[i].task.Trip, h[j].task.Trip) }
func (h taskHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}

func (h *taskHeap) Push(value any) {
	item := value.(*entry)
	item.index = len(*h)
	*h = append(*h, item)
}

func (h *taskHeap) Pop() any {
	old := *h
	index := len(old) - 1
	item := old[index]
	old[index] = nil
	*h = old[:index]
	item.index = -1
	return item
}

func precedes(a, b model.StaleTrip) bool {
	if !a.StaleSince.Equal(b.StaleSince) {
		return a.StaleSince.Before(b.StaleSince)
	}
	return bytes.Compare(a.TripID[:], b.TripID[:]) < 0
}

type Queue struct {
	mu        sync.Mutex
	ready     *sync.Cond
	pending   taskHeap
	entries   map[uuid.UUID]*entry
	capacity  int
	closed    bool
	nextToken uint64
}

func NewQueue(capacity int) (*Queue, error) {
	if capacity <= 0 {
		return nil, fmt.Errorf("position queue capacity must be positive")
	}
	q := &Queue{capacity: capacity, entries: make(map[uuid.UUID]*entry)}
	q.ready = sync.NewCond(&q.mu)
	return q, nil
}

func (q *Queue) Enqueue(trip model.StaleTrip) EnqueueResult {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return EnqueueResult{Status: Closed}
	}
	if _, exists := q.entries[trip.TripID]; exists {
		return EnqueueResult{Status: Duplicate}
	}
	result := EnqueueResult{Status: Queued}
	if len(q.pending) == q.capacity {
		freshest := 0
		for i := 1; i < len(q.pending); i++ {
			if precedes(q.pending[freshest].task.Trip, q.pending[i].task.Trip) {
				freshest = i
			}
		}
		if !precedes(trip, q.pending[freshest].task.Trip) {
			return EnqueueResult{Status: Dropped}
		}
		victim := heap.Remove(&q.pending, freshest).(*entry)
		delete(q.entries, victim.task.Trip.TripID)
		evicted := victim.task
		result.Evicted = &evicted
	}
	q.nextToken++
	item := &entry{task: Task{Trip: trip, Token: q.nextToken}}
	heap.Push(&q.pending, item)
	q.entries[trip.TripID] = item
	q.ready.Signal()
	return result
}

// Next blocks without polling. Close permits draining; Abort discards pending work.
func (q *Queue) Next() (Task, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.pending) == 0 && !q.closed {
		q.ready.Wait()
	}
	if len(q.pending) == 0 {
		return Task{}, false
	}
	item := heap.Pop(&q.pending).(*entry)
	// Keep the entry while processing to deduplicate against in-flight work.
	return item.task, true
}

func (q *Queue) Done(task Task) {
	q.mu.Lock()
	defer q.mu.Unlock()
	item, ok := q.entries[task.Trip.TripID]
	if ok && item.index < 0 && item.task.Token == task.Token {
		delete(q.entries, task.Trip.TripID)
	}
}

func (q *Queue) Cancel(id uuid.UUID) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	item, ok := q.entries[id]
	if !ok || item.index < 0 {
		return false
	}
	heap.Remove(&q.pending, item.index)
	delete(q.entries, id)
	return true
}

func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending)
}

func (q *Queue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.ready.Broadcast()
}

func (q *Queue) Abort() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	for len(q.pending) > 0 {
		item := heap.Pop(&q.pending).(*entry)
		delete(q.entries, item.task.Trip.TripID)
	}
	q.ready.Broadcast()
}
