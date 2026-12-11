package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/mostlygeek/llama-swap/internal/router"
)

// The empty key holds the Settings override for models that inherit globalTTL.
const globalIdleKey = ""

func (s *Server) effectiveIdleTimeout(id string) (int, string) {
	if seconds, ok := s.idleOverrides[id]; ok {
		return seconds, "override"
	}
	if m := s.cfg.Models[id]; !m.IdleInherited {
		return m.UnloadAfter, "model"
	}
	if seconds, ok := s.idleOverrides[globalIdleKey]; ok {
		return seconds, "default"
	}
	return s.cfg.GlobalTTL, "default"
}

func (s *Server) placementSnapshot(ctx context.Context) map[string]any {
	cards := s.local.GPUCards(ctx)
	models := make(map[string]router.ModelRuntime, len(s.cfg.Models))
	s.idleMu.RLock()
	for id, m := range s.cfg.Models {
		v := s.local.ModelRuntime(id)
		_, v.Source = s.effectiveIdleTimeout(id)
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
	if _, exists := s.cfg.Models[id]; !exists || id == "" {
		http.Error(w, "unknown local model", 404)
		return
	}
	s.saveIdleTimeout(w, r, id)
}

func (s *Server) handleGlobalIdleTimeout(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		s.saveIdleTimeout(w, r, globalIdleKey)
		return
	}
	s.idleMu.RLock()
	seconds, ok := s.idleOverrides[globalIdleKey]
	s.idleMu.RUnlock()
	var override *int
	if ok {
		override = &seconds
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{"defaultSeconds": s.cfg.GlobalTTL, "override": override})
}

func parseIdleTimeout(raw json.RawMessage) (*int, bool) {
	var seconds *int
	err := json.Unmarshal(raw, &seconds)
	return seconds, err == nil && (seconds == nil || (*seconds >= 0 && *seconds <= 2147483647))
}

func (s *Server) saveIdleTimeout(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Seconds json.RawMessage `json:"seconds"`
	}
	if !decodeSettings(w, r, &body) {
		return
	}
	seconds, valid := parseIdleTimeout(body.Seconds)
	if !valid {
		http.Error(w, "seconds must be a nonnegative integer up to 2147483647 or null", 400)
		return
	}
	s.idleMu.Lock()
	defer s.idleMu.Unlock()
	if err := s.store.SaveIdleTimeout(r.Context(), id, seconds); err != nil {
		http.Error(w, "unable to save idle timeout", 500)
		return
	}
	s.applyIdle(id, seconds)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) applyIdle(id string, seconds *int) {
	if seconds == nil {
		delete(s.idleOverrides, id)
	} else {
		s.idleOverrides[id] = *seconds
	}
	if id == globalIdleKey {
		for modelID := range s.cfg.Models {
			s.refreshIdleTimeout(modelID)
		}
	} else {
		s.refreshIdleTimeout(id)
	}
}

func (s *Server) refreshIdleTimeout(id string) {
	seconds, _ := s.effectiveIdleTimeout(id)
	s.local.SetIdleTimeout(id, seconds)
}
