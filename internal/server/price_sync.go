package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/pricing"
	"github.com/TheFancyRobot/FancyLM/internal/store"
)

type priceSelection struct {
	Manual  *pricing.Rates
	Mapping string
}

type priceTable struct {
	pricing.Snapshot
	index   *pricing.Index
	matches map[string]pricing.Match
}

// A request captures one immutable selection and one price table. All disk,
// metadata and network work happens outside the inference path.
type priceBook struct {
	selections sync.Map // resolved local ID -> priceSelection
	table      atomic.Pointer[priceTable]
	refreshMu  sync.Mutex
	worker     sync.WaitGroup
}

func (b *priceBook) selection(id string) priceSelection {
	v, _ := b.selections.Load(id)
	sel, _ := v.(priceSelection)
	return sel
}

func (b *priceBook) load(cfg config.Config, st store.Store) error {
	ctx := context.Background()
	overrides, err := st.ModelPricing(ctx)
	if err != nil {
		return err
	}
	mappings, err := st.ModelPriceMappings(ctx)
	if err != nil {
		return err
	}
	for id := range cfg.Models {
		sel := priceSelection{Mapping: mappings[id]}
		if rates, ok := overrides[id]; ok {
			sel.Manual = &rates
		}
		if sel.Manual != nil || sel.Mapping != "" {
			b.selections.Store(id, sel)
		}
	}
	snap, err := st.PriceCatalog(ctx)
	if err != nil {
		return err
	}
	if len(snap.Quotes) > 0 {
		// Restoring a snapshot must not wait on remote metadata.
		cfg.PriceSync.HuggingFace = false
		b.table.Store(b.buildPriceTable(ctx, cfg, snap))
	}
	return nil
}

func (b *priceBook) buildPriceTable(ctx context.Context, cfg config.Config, snap pricing.Snapshot) *priceTable {
	t := &priceTable{Snapshot: snap, index: pricing.NewIndex(snap.Quotes), matches: make(map[string]pricing.Match, len(cfg.Models))}
	paths := map[string]string{}
	names := map[string]string{}
	var unresolved []string
	for id, m := range cfg.Models {
		name := id
		if strings.HasPrefix(id, "library/") && m.Name != "" {
			name = m.Name
		}
		names[id] = name
		path := ""
		if m.Placement != nil {
			path = m.Placement.Path
		}
		paths[id] = path
		match := t.index.Match(name, nil, cfg.PriceSync)
		t.matches[id] = match
		sel := b.selection(id)
		_, manual := cfg.Pricing[id]
		if match.Rates == nil && !manual && sel.Manual == nil && sel.Mapping == "" && cfg.PriceSync.Mappings[id] == "" {
			unresolved = append(unresolved, id)
		}
	}
	lineage := pricing.NewLineage(snap.Parents, paths)
	if cfg.PriceSync.HuggingFace && cfg.PriceSync.Enabled && cfg.PriceSync.Strategy != "explicit" {
		sort.Strings(unresolved)
		lineage.Resolve(ctx, unresolved, t.index)
	}
	t.Parents = lineage.Parents
	for id, name := range names {
		if t.matches[id].Rates != nil && len(cfg.PriceSync.Families) == 0 {
			continue
		}
		if chain := lineage.Chain(id); len(chain) > 0 {
			t.matches[id] = t.index.Match(name, chain, cfg.PriceSync)
		}
	}
	return t
}

func (t *priceTable) status(m pricing.Match, interval time.Duration) pricing.Match {
	stamp := t.SyncedAt
	for _, q := range m.Contributors {
		if !q.SyncedAt.IsZero() && q.SyncedAt.Before(stamp) {
			stamp = q.SyncedAt
		}
		if slices.Contains(t.Failed, q.Source) {
			m.Stale = true
		}
	}
	m.SyncedAt = &stamp
	m.Stale = m.Stale || time.Since(stamp) > interval
	return m
}

func (b *priceBook) resolve(cfg config.Config, id string, sel priceSelection) pricing.Match {
	if sel.Manual != nil {
		return pricing.Match{Source: "manual", Rates: sel.Manual}
	}
	if rates, ok := cfg.Pricing[id]; ok {
		return pricing.Match{Source: "configured", Rates: &rates}
	}
	key := sel.Mapping
	if key == "" {
		key = cfg.PriceSync.Mappings[id]
	}
	if key == "" && !cfg.PriceSync.Enabled && len(cfg.PriceSync.Families) == 0 {
		return pricing.Match{Source: "disabled"}
	}
	t := b.table.Load()
	if t == nil {
		return pricing.Match{Source: "pending", Model: key}
	}
	m := pricing.Match{Source: "unpriced"}
	if key != "" {
		m = t.index.Lookup(key)
	} else if local, ok := t.matches[id]; ok && (cfg.PriceSync.Enabled || local.Source == "equivalent" || local.Source == "missing") {
		m = local
	}
	return t.status(m, cfg.PriceSync.Interval())
}

func (b *priceBook) active(cfg pricing.SyncConfig) bool {
	if cfg.Enabled || len(cfg.Mappings) > 0 || len(cfg.Families) > 0 {
		return true
	}
	active := false
	b.selections.Range(func(_, v any) bool {
		active = v.(priceSelection).Mapping != ""
		return !active
	})
	return active
}

func (s *Server) startPriceSync() {
	b := &s.metrics.prices
	if !b.active(s.cfg.PriceSync) && len(s.cfg.Models) == 0 {
		return
	}
	b.worker.Go(func() {
		ctx := s.shutdownCtx
		for ctx.Err() == nil {
			wait := time.Hour
			if b.active(s.cfg.PriceSync) {
				t, err := s.refreshPrices(ctx, s.cfg.PriceSync.Interval(), pricing.Fetch)
				if err != nil && ctx.Err() == nil {
					s.logs.ProxyLogs.Warnf("price sync: retaining last saved prices: %v", err)
				} else if err == nil {
					wait = max(time.Minute, time.Until(t.SyncedAt.Add(s.cfg.PriceSync.Interval())))
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	})
}

func (s *Server) refreshPrices(ctx context.Context, age time.Duration, fetch func(context.Context, pricing.Snapshot) (pricing.Snapshot, error)) (*priceTable, error) {
	b := &s.metrics.prices
	b.refreshMu.Lock()
	defer b.refreshMu.Unlock()
	old := b.table.Load()
	if old != nil && time.Since(old.SyncedAt) < age {
		return old, nil
	}
	var previous pricing.Snapshot
	if old != nil {
		previous = old.Snapshot
	}
	snap, err := fetch(ctx, previous)
	if err != nil {
		return old, err
	}
	if len(snap.Failed) > 0 {
		s.logs.ProxyLogs.Warnf("price sync: unavailable feeds %v, keeping saved prices where available", snap.Failed)
	}
	table := b.buildPriceTable(ctx, s.cfg, snap)
	if err := s.store.SavePriceCatalog(ctx, table.Snapshot); err != nil {
		return old, fmt.Errorf("saving market prices: %w", err)
	}
	b.table.Store(table)
	return b.table.Load(), nil
}

func (s *Server) handlePriceList(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("model")
	if _, ok := s.cfg.Models[id]; id != "" && !ok {
		http.Error(w, "unknown local model", 404)
		return
	}
	t, err := s.refreshPrices(r.Context(), time.Hour, pricing.Fetch)
	if err != nil && t == nil {
		http.Error(w, "Unable to fetch market prices. Try again or enter rates manually.", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	quotes := t.Quotes
	if strings.HasSuffix(r.URL.Path, "/litellm") {
		quotes = []pricing.Quote{}
		for _, q := range t.Quotes {
			if q.Source == "" || q.Source == "litellm" {
				quotes = append(quotes, q)
			}
		}
	}
	if id == "" {
		json.NewEncoder(w).Encode(quotes)
		return
	}
	match := t.status(t.matches[id], s.cfg.PriceSync.Interval())
	match.Stale = match.Stale || err != nil
	json.NewEncoder(w).Encode(struct {
		Failed []string        `json:"failed,omitempty"`
		Quotes []pricing.Quote `json:"quotes"`
		Match  pricing.Match   `json:"match"`
	}{t.Failed, quotes, match})
}
