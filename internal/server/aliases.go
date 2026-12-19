package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/TheFancyRobot/FancyLM/internal/chain"
	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/event"
	"github.com/TheFancyRobot/FancyLM/internal/swaputil"
)

// Each request uses one immutable set of aliases, including the selector
// reservations and upstream path matching derived from those names.
type aliasRoutes struct {
	cfg        config.Config
	spillovers *selectorSpilloverTracker
	upstream   http.Handler
}

func (s *Server) aliasConfig() config.Config {
	cfg := s.cfg
	if routes := s.aliases.Load(); routes != nil {
		cfg.ModelAliases = routes.cfg.ModelAliases
	}
	return cfg
}

func (s *Server) publishAliases(cfg config.Config) {
	spillovers := newSelectorSpilloverTracker(cfg)
	if prev := s.aliases.Load(); prev != nil {
		for id, state := range spillovers.states {
			if old := prev.spillovers.states[id]; old != nil && slices.Equal(old.targets, state.targets) {
				spillovers.states[id] = old
			}
		}
	}
	upstream := chain.New(
		CreateProfileMiddleware(s),
		CreateUpstreamInflightMiddleware(s.inflight, cfg),
		CreateMetricsMiddleware(s.metrics, cfg),
	).ThenFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleUpstream(cfg.ModelAliases, w, r)
	})
	s.aliases.Store(&aliasRoutes{cfg: cfg, spillovers: spillovers, upstream: upstream})
}

func (s *Server) restoreAliases(edits map[string]string) {
	if len(edits) == 0 {
		return
	}
	cfg := s.cfg
	cfg.ModelAliases = make(map[string]string)
	maps.Copy(cfg.ModelAliases, s.cfg.ModelAliases)
	// Validate the final mappings together. A selector's targets may have
	// traded places through several edits and cannot be restored one by one.
	for name, target := range edits {
		if err := s.setAlias(&cfg, name, target); err != nil {
			s.logs.ProxyLogs.Warnf("skipping saved alias %q: %v", name, err)
		}
	}
	if cfg.ValidateAliasEdit() != nil {
		// Later YAML changes may invalidate individual saved edits.
		clear(cfg.ModelAliases)
		maps.Copy(cfg.ModelAliases, s.cfg.ModelAliases)
		// Retry related edits together so a stale, unrelated mapping
		// cannot undo a valid swap of two selector targets.
		retry := func(names []string) error {
			candidate := cfg
			candidate.ModelAliases = maps.Clone(cfg.ModelAliases)
			for _, name := range names {
				if target, ok := edits[name]; ok {
					if err := s.setAlias(&candidate, name, target); err != nil {
						return err
					}
				}
			}
			if err := candidate.ValidateAliasEdit(); err != nil {
				return err
			}
			cfg = candidate
			return nil
		}
		for _, id := range slices.Sorted(maps.Keys(cfg.Selectors)) {
			// Failed groups are retried individually below.
			_ = retry(cfg.Selectors[id].Targets)
		}
		for _, name := range slices.Sorted(maps.Keys(edits)) {
			if cfg.ModelAliases[name] == edits[name] {
				continue
			}
			if err := retry([]string{name}); err != nil {
				s.logs.ProxyLogs.Warnf("skipping saved alias %q: %v", name, err)
			}
		}
	}
	s.publishAliases(cfg)
}

func (s *Server) setAlias(cfg *config.Config, name, target string) error {
	if _, configured := s.cfg.ModelAliases[name]; !configured {
		if _, _, reserved := cfg.DiscoveryPeerFor(name); reserved {
			return fmt.Errorf("%q is reserved for peer discovery", name)
		}
	}
	if target == "" {
		delete(cfg.ModelAliases, name)
	} else {
		cfg.ModelAliases[name] = target
	}
	return nil
}

type aliasTarget struct {
	Value string `json:"value"`
	Group string `json:"group"`
	Name  string `json:"name,omitempty"`
}

func (s *Server) handleAliases(w http.ResponseWriter, r *http.Request) {
	cfg := s.aliasConfig()
	targets := []aliasTarget{}
	for id, model := range cfg.Models {
		targets = append(targets, aliasTarget{id, "Local", s.modelName(id, model.Name)})
		for _, variant := range model.Aliases {
			targets = append(targets, aliasTarget{variant, "Model variants", id})
		}
	}
	for peer := range cfg.Peers {
		for _, model := range cfg.PeerModelIDs(peer) {
			targets = append(targets, aliasTarget{config.PeerModelFQN(peer, model), "Peers", ""})
		}
	}
	for id, selector := range cfg.Selectors {
		if cfg.SelectorEnabled(selector) {
			targets = append(targets, aliasTarget{id, "Selectors", selector.Name})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{"aliases": cfg.ModelAliases, "defaults": s.cfg.ModelAliases, "targets": targets})
}

type aliasMapping struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

func (s *Server) handleEditAlias(w http.ResponseWriter, r *http.Request) {
	var edit struct {
		Before *aliasMapping `json:"before"`
		After  *aliasMapping `json:"after"`
	}
	if !decodeSettings(w, r, &edit) {
		return
	}
	before, after := edit.Before, edit.After
	if before == nil && after == nil || after != nil && after.Target == "" {
		http.Error(w, "Provide an alias name and a target model.", http.StatusBadRequest)
		return
	}

	s.aliasMu.Lock()
	defer s.aliasMu.Unlock()
	cfg := s.aliasConfig()
	if before != nil && (before.Target == "" || cfg.ModelAliases[before.Name] != before.Target) {
		http.Error(w, "This alias has changed. Refresh and try again.", http.StatusConflict)
		return
	}
	aliases := make(map[string]string, len(cfg.ModelAliases)+1)
	maps.Copy(aliases, cfg.ModelAliases)
	cfg.ModelAliases = aliases
	changes := make(map[string]*string)
	if before != nil {
		delete(aliases, before.Name)
		changes[before.Name] = nil
		if _, yaml := s.cfg.ModelAliases[before.Name]; yaml {
			changes[before.Name] = new("")
		}
	}
	if after != nil {
		if _, exists := aliases[after.Name]; exists {
			http.Error(w, "An alias with this name already exists.", http.StatusConflict)
			return
		}
		if err := s.setAlias(&cfg, after.Name, after.Target); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		changes[after.Name] = &after.Target
		if s.cfg.ModelAliases[after.Name] == after.Target {
			changes[after.Name] = nil
		}
	}
	if err := cfg.ValidateAliasEdit(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.SaveModelAliasEdits(r.Context(), changes); err != nil {
		http.Error(w, "Could not save the alias. No changes were applied.", http.StatusInternalServerError)
		return
	}
	s.publishAliases(cfg)
	event.Emit(swaputil.ModelSettingsChangedEvent{Aliases: true})
	s.handleAliases(w, r)
}
