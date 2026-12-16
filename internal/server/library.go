package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/TheFancyRobot/FancyLM/internal/event"
	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/TheFancyRobot/FancyLM/internal/pricing"
	"github.com/TheFancyRobot/FancyLM/internal/store"
	"github.com/TheFancyRobot/FancyLM/internal/swaputil"
)

type LibraryEditor func(context.Context, *Server, *modellibrary.Library) error

var ErrCatalogBusy = errors.New("the model catalog is in use. Retry after local workers are idle and unloaded")

// Hold admissions and settings writes while replacing the immutable catalog.
func (s *Server) LockIdleCatalog() (unlock func(), err error) {
	if !s.catalogUse.TryLock() {
		return nil, ErrCatalogBusy
	}
	if len(s.local.RunningModels()) > 0 {
		s.catalogUse.Unlock()
		return nil, ErrCatalogBusy
	}
	return s.catalogUse.Unlock, nil
}

func (s *Server) usingCatalog(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.catalogUse.TryRLock() {
			http.Error(w, "catalog update in progress. Retry", 503)
			return
		}
		defer s.catalogUse.RUnlock()
		if s.shuttingDown.Load() {
			http.Error(w, "catalog changed. Retry", 503)
			return
		}
		next(w, r)
	}
}

func decodeSettings(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid settings JSON", 400)
		return false
	}
	return true
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	lib, err := s.store.ModelLibrary(r.Context())
	if err != nil {
		http.Error(w, "unable to read model library", 500)
		return
	}
	s.writeLibrary(w, lib)
}

func (s *Server) writeLibrary(w http.ResponseWriter, lib modellibrary.Library) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{"directories": lib.Directories, "found": len(lib.Models)})
}

func (s *Server) handleSaveLibrary(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Directories *[]modellibrary.Directory `json:"directories"`
	}
	if !decodeSettings(w, r, &body) {
		return
	}
	if body.Directories == nil {
		http.Error(w, "directories must be a list", 400)
		return
	}
	if s.EditLibrary == nil {
		http.Error(w, "library editing is unavailable", 503)
		return
	}
	if !s.scanMu.TryLock() {
		http.Error(w, "another scan is running", 409)
		return
	}
	defer s.scanMu.Unlock()
	lib, err := modellibrary.Scan(r.Context(), *body.Directories)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err = s.EditLibrary(r.Context(), s, &lib); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, ErrCatalogBusy) {
			status = http.StatusConflict
		}
		http.Error(w, err.Error(), status)
		return
	}
	s.writeLibrary(w, lib)
}

func (s *Server) modelName(id, fallback string) string {
	s.idleMu.RLock()
	defer s.idleMu.RUnlock()
	if label := s.labels[id]; label != "" {
		return label
	}
	return fallback
}

func (s *Server) handleReadSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("model")
	if _, ok := s.cfg.Models[id]; id != "" && !ok {
		http.Error(w, "unknown local model", http.StatusNotFound)
		return
	}
	thinking, err := getThinkingTagSettings(r.Context(), s.cfg, s.store, id)
	if err != nil {
		http.Error(w, "unable to read thinking tag settings", http.StatusInternalServerError)
		return
	}
	settings := struct {
		thinkingTagSettings
		Pricing        *pricing.Rates `json:"pricing,omitempty"`
		PriceMatch     *pricing.Match `json:"priceMatch,omitempty"`
		PriceMapping   string         `json:"priceMapping,omitempty"`
		DefaultMapping string         `json:"defaultMapping,omitempty"`
		DefaultPricing *pricing.Rates `json:"defaultPricing,omitempty"`
	}{thinkingTagSettings: thinking}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if id != "" {
		if rates, ok := s.cfg.Pricing[id]; ok {
			settings.DefaultPricing = &rates
		}
		sel := s.metrics.prices.selection(id)
		settings.Pricing = sel.Manual
		settings.PriceMapping = sel.Mapping
		settings.DefaultMapping = s.cfg.PriceSync.Mappings[id]
		match := s.metrics.prices.resolve(s.cfg, id, sel)
		if match.Source != "disabled" {
			settings.PriceMatch = &match
		}
	}
	json.NewEncoder(w).Encode(settings)
}

func (s *Server) handleModelSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("model")
	m, ok := s.cfg.Models[id]
	if !ok {
		http.Error(w, "unknown local model", 404)
		return
	}
	var body struct {
		PriceMapping         *string         `json:"priceMapping"`
		Pricing              json.RawMessage `json:"pricing"`
		PolyStrata           json.RawMessage `json:"polystrata"`
		Engine               json.RawMessage `json:"engine"`
		Label                *string         `json:"label"`
		Seconds              json.RawMessage `json:"seconds"`
		SuppressThinkingTags json.RawMessage `json:"suppressThinkingTags"`
	}
	if !decodeSettings(w, r, &body) {
		return
	}
	seconds, valid := parseIdleTimeout(body.Seconds)
	if body.Label == nil || !valid {
		http.Error(w, "provide a label and an idle timeout of 0 to 2147483647 seconds (or null to inherit)", 400)
		return
	}
	label := strings.TrimSpace(*body.Label)
	if utf8.RuneCountInString(label) > 200 || strings.IndexFunc(label, unicode.IsControl) >= 0 {
		http.Error(w, "use a single-line label of up to 200 characters", 400)
		return
	}
	settings := store.ModelSettings{Label: label, Seconds: seconds}
	if body.PriceMapping != nil {
		if key := *body.PriceMapping; key != "" {
			t := s.metrics.prices.table.Load()
			if t == nil || t.index.Lookup(key).Rates == nil {
				http.Error(w, "select a valid catalog price key", 400)
				return
			}
		}
		settings.PriceMapping = body.PriceMapping
	}
	if body.Pricing != nil {
		settings.UpdatePricing = true
		var rates *pricing.Rates
		decoder := json.NewDecoder(bytes.NewReader(body.Pricing))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&rates) != nil || (rates != nil && rates.Validate() != nil) {
			http.Error(w, "provide valid input, output and optional cache rates in USD per million tokens, or null", http.StatusBadRequest)
			return
		}
		settings.Pricing = rates
	}
	if body.PolyStrata != nil {
		engine := s.cfg.SplitEngine(id)
		if engine == "" {
			http.Error(w, "GPU split overrides require a PolyStrata or Xolotl model", http.StatusBadRequest)
			return
		}
		settings.UpdatePolyStrata = true
		decoder := json.NewDecoder(bytes.NewReader(body.PolyStrata))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&settings.PolyStrata) != nil {
			http.Error(w, "provide integer GPU split settings or null to reset", http.StatusBadRequest)
			return
		}
		if split := settings.PolyStrata; split != nil {
			if err := split.Validate(s.cfg.GPUPlacement, engine, m.Placement.Parallel); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	if body.Engine != nil {
		var name string
		if json.Unmarshal(body.Engine, &name) != nil || (name != "" && !s.cfg.AllowsEngine(id, name)) {
			http.Error(w, "choose a compatible configured engine or reset to the default", http.StatusBadRequest)
			return
		}
		settings.Engine = &name
	}
	if body.SuppressThinkingTags != nil {
		settings.UpdateThinkingTags = true
		if json.Unmarshal(body.SuppressThinkingTags, &settings.SuppressThinkingTags) != nil {
			http.Error(w, "provide suppressThinkingTags as true, false, or null", http.StatusBadRequest)
			return
		}
		if settings.SuppressThinkingTags != nil && len(m.Filters.BanTokensWhenThinkingOff) == 0 {
			http.Error(w, "configure filters.banTokensWhenThinkingOff for this model first", http.StatusBadRequest)
			return
		}
	}
	s.idleMu.Lock()
	if err := s.store.SaveModelSettings(r.Context(), id, settings); err != nil {
		s.idleMu.Unlock()
		http.Error(w, "unable to save model settings", 500)
		return
	}
	if label == "" {
		delete(s.labels, id)
	} else {
		s.labels[id] = label
	}
	if settings.UpdatePricing || settings.PriceMapping != nil {
		sel := s.metrics.prices.selection(id)
		if settings.UpdatePricing {
			sel.Manual = settings.Pricing
		}
		if settings.PriceMapping != nil {
			sel.Mapping = *settings.PriceMapping
		}
		s.metrics.prices.selections.Store(id, sel)
	}
	if settings.UpdatePolyStrata {
		s.local.SetPolyStrataOverride(id, settings.PolyStrata)
	}
	if settings.Engine != nil {
		s.local.SetEngineOverride(id, *settings.Engine)
	}
	s.applyIdle(id, seconds)
	s.idleMu.Unlock()
	event.Emit(swaputil.ModelSettingsChangedEvent{})
	w.WriteHeader(http.StatusNoContent)
}
