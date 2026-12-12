package server

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/mostlygeek/llama-swap/internal/config"
	"github.com/mostlygeek/llama-swap/internal/store"
)

type thinkingTagSettings struct {
	Available bool  `json:"available"`
	Enabled   bool  `json:"enabled"`
	Default   bool  `json:"defaultEnabled"`
	Override  *bool `json:"override"`
}

func getThinkingTagSettings(ctx context.Context, cfg config.Config, st store.Store, id string) (thinkingTagSettings, error) {
	m := cfg.Models[id]
	if id != "" && len(m.Filters.BanTokensWhenThinkingOff) == 0 {
		return thinkingTagSettings{}, nil
	}
	global, model, err := st.ThinkingTagOverrides(ctx, id)
	if err != nil {
		return thinkingTagSettings{}, err
	}
	settings := thinkingTagSettings{
		Available: true,
		Default:   cfg.SuppressThinkingTags,
		Override:  global,
	}
	if id != "" {
		switch {
		case m.SuppressThinkingTags != nil:
			settings.Default = *m.SuppressThinkingTags
		case global != nil:
			settings.Default = *global
		}
		settings.Override = model
	}
	settings.Enabled = settings.Default
	if settings.Override != nil {
		settings.Enabled = *settings.Override
	}
	return settings, nil
}

func (s *Server) handleThinkingTagSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("model")
	if _, ok := s.cfg.Models[id]; id != "" && !ok {
		http.Error(w, "unknown local model", http.StatusNotFound)
		return
	}
	settings, err := getThinkingTagSettings(r.Context(), s.cfg, s.store, id)
	if err != nil {
		http.Error(w, "unable to read thinking tag settings", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(settings)
}

func (s *Server) handleSaveGlobalThinkingTagSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled json.RawMessage `json:"enabled"`
	}
	if !decodeSettings(w, r, &body) {
		return
	}
	var enabled *bool
	if json.Unmarshal(body.Enabled, &enabled) != nil {
		http.Error(w, "provide enabled as true, false, or null", http.StatusBadRequest)
		return
	}
	if err := s.store.SaveGlobalThinkingTagOverride(r.Context(), enabled); err != nil {
		http.Error(w, "unable to save thinking tag settings", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
