package router

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/placement"
	"github.com/TheFancyRobot/FancyLM/internal/process"
	"github.com/stretchr/testify/require"
)

func TestPlacement_ReclaimsWorkerAfterRequestFinishesDuringProbe(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("test requires sleep")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	model := config.ModelConfig{Cmd: "sleep 30", Proxy: upstream.URL, CheckEndpoint: "/health", UnloadTimeout: 1}
	logs := logmon.NewGroup(io.Discard, true, true, true)
	p, err := process.New(t.Context(), "resident", model, logs.UpstreamLogs, logs.ProxyLogs)
	require.NoError(t, err)
	b := newTestBaseWithConfig(t, config.Config{Models: map[string]config.ModelConfig{"resident": model}},
		map[string]process.Process{"resident": p}, &stubPlanner{})
	require.NoError(t, p.EnsureReady(t.Context(), 5*time.Second))
	p.SetLaunch(&placement.Launch{Needs: map[string]int{"gpu": 100}})

	inventory := make(chan []placement.Resident, 1)
	b.inventoryCh <- inventory
	victims := <-inventory
	require.Len(t, victims, 1)

	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/completion", nil))
	require.Equal(t, http.StatusOK, w.Code)
	_, last, _ := p.Idle()
	require.True(t, last.After(victims[0].LastUse))

	done := make(chan bool, 1)
	b.idleCh <- idleEviction{ctx: t.Context(), target: "next", victims: victims, done: done}
	require.True(t, <-done)
	require.Equal(t, process.StateStopped, p.State())
}

func TestPlacementQueue_OrderBackfillAndCancellation(t *testing.T) {
	var q placementQueue
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	first := q.join("first", 0)
	second := q.join("second", 0)
	removed := q.join("removed", 1)
	third := q.join("third", 0)
	urgent := q.join("urgent", 1)
	require.NoError(t, first.wait(ctx))
	q.leave(removed)
	require.Equal(t, 0, q.position("removed"))
	require.Equal(t, 1, q.position("first"))
	require.Equal(t, 2, q.position("urgent"))
	q.yield(first)
	require.NoError(t, urgent.wait(ctx))
	q.leave(urgent)
	require.NoError(t, second.wait(ctx))
	q.yield(second)
	require.NoError(t, third.wait(ctx))
	q.leave(third)
	require.NoError(t, first.wait(ctx))
	q.leave(first)
	require.NoError(t, second.wait(ctx))
	q.leave(second)
	require.Empty(t, q.pending)
}

func TestPlacement_ProtectReservationsAcrossEngineRestart(t *testing.T) {
	cards := []placement.Card{
		{ID: "03", Total: 30704, Free: 2237},
		{ID: "43", Total: 30704, Free: 27286},
		{ID: "83", Total: 30704, Free: 2324},
		{ID: "c7", Total: 30704, Free: 30687},
	}
	large := &placement.Launch{Engine: "polystrata", Needs: map[string]int{"03": 28721, "43": 28721, "83": 28721}}
	reserveLaunches(cards, map[string]*placement.Launch{"qwen38": large})
	for _, card := range cards[:3] {
		require.Equal(t, 1983, card.Free)
		require.Equal(t, "qwen38", card.HeldBy)
	}
	require.Equal(t, 30687, cards[3].Free)
	require.Empty(t, cards[3].HeldBy)
	cfg := config.GPUPlacement{ReserveMiB: 1024}
	m := config.ModelConfig{Proxy: "http://localhost:18100", Placement: &config.ModelPlacement{Engine: "simulated", SimulatedMiB: 48529}}
	var planner placement.Planner
	plan := func(idle ...placement.Resident) *placement.Launch {
		t.Helper()
		l, err := planner.Propose(t.Context(), cfg, "next", m, cards, idle)
		require.NoError(t, err)
		return l
	}
	require.Nil(t, plan(), "the two-card model must wait for the active split")
	m.Placement.SimulatedMiB = 24642
	require.Equal(t, map[string]int{"c7": 24642}, plan().Needs)
	small := &placement.Launch{Engine: "llama.cpp", Needs: map[string]int{"c7": 24681}}
	reserveLaunches(cards, map[string]*placement.Launch{"qwen36": small, "qwen38": large})
	require.Nil(t, plan())
	// Older large worker is idle, but the more recent small one suffices.
	l := plan(placement.Resident{Model: "qwen38", Needs: large.Needs}, placement.Resident{Model: "qwen36", Needs: small.Needs})
	require.Equal(t, []string{"qwen36"}, l.Evict)
	require.Equal(t, map[string]int{"c7": 24642}, l.Needs)
	m.Placement.SimulatedMiB = 48529
	require.Equal(t, []string{"qwen38"}, plan(placement.Resident{Model: "qwen38", Needs: large.Needs}).Evict)
}

func TestPlacement_SharedReservationsRespectLowerReading(t *testing.T) {
	cards := []placement.Card{{ID: "a", Total: 10000, Free: 9999}, {ID: "b", Total: 10000, Free: 100}}
	reserveLaunches(cards, map[string]*placement.Launch{
		"one": {Needs: map[string]int{"a": 4000, "b": 2000}},
		"two": {Needs: map[string]int{"a": 3000}},
	})
	require.Equal(t, 3000, cards[0].Free)
	require.Equal(t, 100, cards[1].Free)
}

func TestPlacement_ExternalUsageDuringRestart(t *testing.T) {
	cards := []placement.Card{{ID: "a", Total: 10000, Free: 8000}}
	reserveLaunches(cards, map[string]*placement.Launch{"busy": {Needs: map[string]int{"a": 6000}, ExternalMiB: map[string]int{"a": 2000}}})
	require.Equal(t, 2000, cards[0].Free)
}

func TestPlacement_WaitsForPostProbeGPUReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &baseRouter{}
		probeDone := time.Now()
		needs := map[string]int{"a": 15216}
		var calls int
		cards, err := b.waitForGPUCards(t.Context(), probeDone, needs, func(context.Context) []placement.Card {
			calls++
			if calls == 1 {
				return []placement.Card{{ID: "a", Sampled: probeDone.Add(-time.Millisecond), Free: 16000}}
			}
			return []placement.Card{{ID: "a", Sampled: time.Now(), Free: 14000}}
		})
		require.NoError(t, err)
		require.Equal(t, 2, calls)
		require.Len(t, cards, 1)
		require.Equal(t, 14000, cards[0].Free)

		cards, err = b.waitForGPUCards(t.Context(), probeDone, needs, func(context.Context) []placement.Card {
			return []placement.Card{{ID: "a", Sampled: probeDone, Free: 16000}}
		})
		require.NoError(t, err)
		require.Nil(t, cards)
	})
}
