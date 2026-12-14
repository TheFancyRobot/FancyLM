package main

import (
	"context"
	"math"
	"net/http"
	"strings"
	"sync"

	"github.com/TheFancyRobot/FancyLM/internal/swaputil"

	"golang.org/x/sync/semaphore"
)

// A request holds one permit from server selection through the last streamed
// byte, including time in the scheduler. An exclusive waiter prevents later
// arrivals from extending the drain. Both listeners share the same gate.
type reloadGate struct {
	permits *semaphore.Weighted
}

func newReloadGate() *reloadGate {
	return &reloadGate{permits: semaphore.NewWeighted(math.MaxInt64)}
}

func (g *reloadGate) drain(ctx context.Context) (func(), error) {
	if err := g.permits.Acquire(ctx, math.MaxInt64); err != nil {
		return nil, err
	}
	return func() { g.permits.Release(math.MaxInt64) }, nil
}

func (g *reloadGate) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !bypassDrain(r) {
			if err := g.permits.Acquire(r.Context(), 1); err != nil {
				return
			}
			release := func() { g.permits.Release(1) }
			if swaputil.IsWebSocketUpgrade(r) {
				// Only the resolved local model can decide whether the socket
				// participates in lifecycle tracking.
				release = sync.OnceFunc(release)
				r = swaputil.WithWebsocketRelease(r, release)
			}
			defer release()
		}
		next(w, r)
	}
}

// Dashboard streams live until shutdown, and an operator may need to
// inspect or cancel a queued request to let a drain finish.
func bypassDrain(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		switch r.URL.Path {
		case "/health", "/wol-health", "/api/placement", "/api/placement/events", "/api/events", "/api/events/logs", "/logs/stream":
			return true
		}
		return strings.HasPrefix(r.URL.Path, "/logs/stream/")
	case http.MethodPost:
		return strings.HasPrefix(r.URL.Path, "/api/inflight/") && strings.HasSuffix(r.URL.Path, "/cancel")
	}
	return false
}
