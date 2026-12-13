package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
		b.install(cfg, snap)
	}
	return nil
}

func (b *priceBook) install(cfg config.Config, snap pricing.Snapshot) {
	t := &priceTable{Snapshot: snap, index: pricing.NewIndex(snap.Quotes), matches: make(map[string]pricing.Match, len(cfg.Models))}
	for id, m := range cfg.Models {
		name := id
		if strings.HasPrefix(id, "library/") && m.Name != "" {
			name = m.Name
		}
		match := t.index.Match(name, "", cfg.PriceSync.Providers)
		if match.Rates == nil && m.Placement != nil && m.Placement.Path != "" {
			if base := pricing.BaseModel(m.Placement.Path); base != "" {
				match = t.index.Match(name, base, cfg.PriceSync.Providers)
			}
		}
		t.matches[id] = match
	}
	b.table.Store(t)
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
	if key == "" && !cfg.PriceSync.Enabled {
		return pricing.Match{Source: "disabled"}
	}
	t := b.table.Load()
	if t == nil {
		return pricing.Match{Source: "pending", Model: key}
	}
	m := pricing.Match{Source: "unpriced"}
	if key != "" {
		m = t.index.Lookup(key)
	} else if local, ok := t.matches[id]; ok {
		m = local
	}
	m.SyncedAt = &t.SyncedAt
	m.Stale = time.Since(t.SyncedAt) > cfg.PriceSync.Interval()
	return m
}

func (b *priceBook) active(cfg pricing.SyncConfig) bool {
	if cfg.Enabled || len(cfg.Mappings) > 0 {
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

func (s *Server) refreshPrices(ctx context.Context, age time.Duration, fetch func(context.Context) ([]pricing.Quote, error)) (*priceTable, error) {
	b := &s.metrics.prices
	b.refreshMu.Lock()
	defer b.refreshMu.Unlock()
	old := b.table.Load()
	if old != nil && time.Since(old.SyncedAt) < age {
		return old, nil
	}
	quotes, err := fetch(ctx)
	if err != nil {
		return old, err
	}
	snap := pricing.Snapshot{SyncedAt: time.Now().UTC(), Quotes: quotes}
	if err := s.store.SavePriceCatalog(ctx, snap); err != nil {
		return old, fmt.Errorf("saving LiteLLM prices: %w", err)
	}
	b.install(s.cfg, snap)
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
		http.Error(w, "Unable to fetch LiteLLM prices. Try again or enter rates manually.", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if id == "" {
		json.NewEncoder(w).Encode(t.Quotes)
		return
	}
	match := t.matches[id]
	match.SyncedAt = &t.SyncedAt
	match.Stale = err != nil
	json.NewEncoder(w).Encode(struct {
		Quotes []pricing.Quote `json:"quotes"`
		Match  pricing.Match   `json:"match"`
	}{t.Quotes, match})
}
