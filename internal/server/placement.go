package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/mostlygeek/llama-swap/internal/config"
	"github.com/mostlygeek/llama-swap/internal/router"
)

func defaultIdle(c config.Config, m config.ModelConfig) int {
	if m.UnloadAfter > 0 {
		return m.UnloadAfter
	}
	if c.GlobalTTL > 0 {
		return c.GlobalTTL
	}
	return 300
}

func (s *Server) placementSnapshot(ctx context.Context) map[string]any {
	cards := s.local.GPUCards(ctx)
	models := make(map[string]router.ModelRuntime, len(s.cfg.Models))
	s.idleMu.RLock()
	for id, m := range s.cfg.Models {
		v := s.local.ModelRuntime(id)
		switch {
		case s.idleOverrides[id] > 0:
			v.Source = "override"
		case !m.IdleInherited && m.UnloadAfter > 0:
			v.Source = "model"
		default:
			v.Source = "default"
		}
		v.LabelOverride = s.labels[id]
		v.DefaultLabel = m.Name
		models[id] = v
	}
	s.idleMu.RUnlock()
	return map[string]any{"cards": cards, "models": models, "simulated": len(s.cfg.GPUPlacement.SimulatedGPUs) > 0, "time": time.Now()}
}

func (s *Server) handlePlacement(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(s.placementSnapshot(r.Context()))
}

func (s *Server) handlePlacementEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	ctl := http.NewResponseController(w)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		data, err := json.Marshal(s.placementSnapshot(r.Context()))
		if err != nil {
			return
		}
		if _, err = fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return
		}
		if ctl.Flush() != nil {
			return
		}
		select {
		case <-tick.C:
		case <-r.Context().Done():
			return
		case <-s.shutdownCtx.Done():
			return
		}
	}
}

func (s *Server) handleIdleTimeout(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("model")
	m, exists := s.cfg.Models[id]
	if !exists {
		http.Error(w, "unknown local model", 404)
		return
	}
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if err := decoder.Decode(&fields); err != nil || len(fields) != 1 || fields["seconds"] == nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "expected a seconds field", 400)
		return
	}
	var seconds *int
	if err := json.Unmarshal(fields["seconds"], &seconds); err != nil || (seconds != nil && (*seconds <= 0 || *seconds > 2147483647)) {
		http.Error(w, "seconds must be a positive integer or null", 400)
		return
	}
	s.idleMu.Lock()
	defer s.idleMu.Unlock()
	if err := s.store.SaveIdleTimeout(r.Context(), id, seconds); err != nil {
		http.Error(w, "unable to save idle timeout", 500)
		return
	}
	s.applyIdle(id, m, seconds)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) applyIdle(id string, m config.ModelConfig, seconds *int) {
	n := defaultIdle(s.cfg, m)
	if seconds == nil {
		delete(s.idleOverrides, id)
	} else {
		n = *seconds
		s.idleOverrides[id] = n
	}
	s.local.SetIdleTimeout(id, n)
}
