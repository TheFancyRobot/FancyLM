package server

import (
	"cmp"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
)

// Raw model YAML can run arbitrary commands. Ordinary dashboard access must
// neither grant this privilege nor reveal saved commands and environment data.
func (s *Server) handleModelConfiguration(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("model")
	m, ok := s.cfg.Models[id]
	if !ok {
		http.Error(w, "unknown local model", http.StatusNotFound)
		return
	}
	key := s.ModelEditorKey
	supplied := r.Header.Get("X-FancyLM-Model-Editor-Key")
	admin := key != "" && subtle.ConstantTimeCompare([]byte(key), []byte(supplied)) == 1
	if supplied != "" && !admin {
		http.Error(w, "Invalid model editor key", http.StatusForbidden)
		return
	}
	if !s.scanMu.TryLock() {
		http.Error(w, "Another catalog edit is in progress", http.StatusConflict)
		return
	}
	defer s.scanMu.Unlock()
	lib, err := s.store.ModelLibrary(r.Context())
	if err != nil {
		http.Error(w, "Unable to read the catalog", http.StatusInternalServerError)
		return
	}
	saved := lib.Edits[id]
	if r.Method == http.MethodGet {
		current := map[string]any{
			"concurrencyLimit": m.ConcurrencyLimit, "unloadTimeout": m.UnloadTimeout,
			"keepalive": m.Timeouts.KeepAlive, "tlsHandshake": m.Timeouts.TLSHandshake, "expectContinue": m.Timeouts.ExpectContinue,
			"connect": m.Timeouts.Connect, "responseHeader": m.Timeouts.ResponseHeader, "idleConn": m.Timeouts.IdleConn,
		}
		if p := m.Placement; p != nil {
			current["context"] = p.Context
			if p.Engine == "polystrata" {
				current["polystrataMtp"] = cmp.Or(p.PolyStrataMTP, "auto")
			}
			if s.cfg.SupportsHybrid(id) {
				current["mtp"] = cmp.Or(p.MTP, "auto")
				for _, name := range s.cfg.EngineOptions(id) {
					if s.cfg.Engines[name].Type == "ik_llama.cpp" {
						current["ikMtp"] = cmp.Or(p.IKMTP, "auto")
					}
				}
				mode := p.Hybrid
				if mode == "" {
					mode = "auto"
				}
				current["hybrid"] = mode
				current["ramMiB"] = p.RAMMiB
				current["expertCacheMiB"] = p.ExpertCacheMiB
			}
			if !config.IsStrata(p.Engine) && p.OpenVINOPath == "" {
				current["parallel"] = p.Parallel
			}
		}
		if !admin {
			saved.Advanced = ""
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"current": current, "overrides": saved, "advancedEnabled": key != "", "hasAdvanced": lib.Edits[id].Advanced != ""})
		return
	}
	if s.EditLibrary == nil {
		http.Error(w, "Catalog editing is unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Overrides      *modellibrary.ModelEdit `json:"overrides"`
		UpdateAdvanced bool                    `json:"updateAdvanced"`
	}
	if !decodeSettings(w, r, &body) {
		return
	}
	if body.Overrides == nil {
		http.Error(w, "Provide model overrides", http.StatusBadRequest)
		return
	}
	edit := *body.Overrides
	if !admin && (body.UpdateAdvanced || edit.Advanced != "") {
		http.Error(w, "Advanced edits require a model editor key", http.StatusForbidden)
		return
	}
	if !body.UpdateAdvanced {
		edit.Advanced = saved.Advanced
	} else {
		edit.Advanced = strings.TrimSpace(edit.Advanced)
	}
	if lib.Edits == nil {
		lib.Edits = make(map[string]modellibrary.ModelEdit)
	}
	if edit == (modellibrary.ModelEdit{}) {
		delete(lib.Edits, id)
	} else {
		lib.Edits[id] = edit
	}
	if err := s.EditLibrary(r.Context(), s, &lib); err != nil {
		if errors.Is(err, ErrCatalogBusy) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if admin {
			http.Error(w, err.Error(), http.StatusBadRequest)
		} else {
			http.Error(w, "Unable to apply these settings. Check the model limits and server configuration.", http.StatusBadRequest)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
