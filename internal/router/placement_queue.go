package router

import (
	"context"
	"slices"
	"sync"
	"time"
)

// One ticket per shared cold start, registered by the scheduler in arrival
// order. Give every waiting model at the same priority a turn before
// retrying a miss, even if the previous probe took longer than the delay.
type placementQueue struct {
	mu      sync.Mutex
	pending []*placementTicket
	owner   *placementTicket
}

type placementTicket struct {
	model    string
	priority int
	turn     chan struct{}
	retryAt  time.Time
	timer    *time.Timer
}

func (q *placementQueue) join(model string, priority int) *placementTicket {
	q.mu.Lock()
	defer q.mu.Unlock()
	t := &placementTicket{model: model, priority: priority, turn: make(chan struct{}, 1)}
	i := len(q.pending)
	for i > 0 && q.pending[i-1].priority < priority {
		i--
	}
	q.pending = slices.Insert(q.pending, i, t)
	q.dispatch()
	return t
}

func (q *placementQueue) dispatch() {
	if q.owner != nil {
		return
	}
	now := time.Now()
	for _, t := range q.pending {
		if !t.retryAt.After(now) {
			q.owner = t
			t.turn <- struct{}{}
			return
		}
	}
}

func (t *placementTicket) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.turn:
		return ctx.Err()
	}
}

// Only one probe or launch may be in progress. Keep the turn across a
// committed eviction so another request cannot steal the released capacity.
func (q *placementQueue) yield(t *placementTicket) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.owner = nil
	i := slices.Index(q.pending, t)
	for i+1 < len(q.pending) && q.pending[i+1].priority == t.priority {
		q.pending[i] = q.pending[i+1]
		i++
	}
	q.pending[i] = t
	const delay = 350 * time.Millisecond
	t.retryAt = time.Now().Add(delay)
	t.timer = time.AfterFunc(delay, func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.dispatch()
	})
	q.dispatch()
}

func (q *placementQueue) leave(t *placementTicket) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if t.timer != nil {
		t.timer.Stop()
	}
	i := slices.Index(q.pending, t)
	q.pending = slices.Delete(q.pending, i, i+1)
	if q.owner == t {
		q.owner = nil
	}
	q.dispatch()
}

// Retry on a drain without waiting for the next telemetry poll.
func (q *placementQueue) wake() {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, t := range q.pending {
		if t.timer != nil {
			t.timer.Stop()
			t.timer = nil
		}
		t.retryAt = time.Time{}
	}
	q.dispatch()
}

func (q *placementQueue) position(id string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	if q.owner != nil {
		if q.owner.model == id {
			return 1
		}
		n++
	}
	for _, t := range q.pending {
		if t != q.owner {
			n++
			if t.model == id {
				return n
			}
		}
	}
	return 0
}
