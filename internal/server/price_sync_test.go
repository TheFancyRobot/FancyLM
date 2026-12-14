package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/pricing"
	"github.com/TheFancyRobot/FancyLM/internal/store"
	"github.com/TheFancyRobot/FancyLM/internal/store/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestServer_PriceSync(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
priceSync:
  enabled: true
  intervalHours: 12
  mappings:
    remote/custom: api/other
    remote/gone: retired/chat
models:
  local/chat-GGUF:Q5_K_M:
    aliases: [alias]
    cmd: fake --port ${PORT}
`))
	require.NoError(t, err)
	require.Equal(t, 12*time.Hour, cfg.PriceSync.Interval())
	const id = "local/chat-GGUF:Q5_K_M"
	path := filepath.Join(t.TempDir(), "db")
	db, err := sqlite.New(path, "")
	require.NoError(t, err)
	quotes := func(input float64) []pricing.Quote {
		return []pricing.Quote{
			{Model: "api/chat", Rates: pricing.Rates{Input: new(input - 0.5), Output: new(2.0)}},
			{Model: "deepinfra::org/chat", Source: "deepinfra", Provider: "deepinfra", Rates: pricing.Rates{Input: new(input + 0.5), Output: new(2.0)}},
			{Model: "api/other", Rates: pricing.Rates{Input: new(4.0), Output: new(2.0)}},
		}
	}
	require.NoError(t, db.SavePriceCatalog(t.Context(), pricing.Snapshot{SyncedAt: time.Now(), Quotes: quotes(1)}))
	open := func() *Server {
		s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, db, BuildInfo{}, nil, nil, nil, nil)
		require.NoError(t, err)
		return s
	}
	s := open()
	stop := func() { require.NoError(t, s.Shutdown(time.Second)); require.NoError(t, db.Close()) }
	call := func(method, url, body string, code int) gjson.Result {
		t.Helper()
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(method, url, strings.NewReader(body)))
		require.Equal(t, code, w.Code, w.Body.String())
		return gjson.ParseBytes(w.Body.Bytes())
	}
	infer := func(want string) {
		t.Helper()
		handler := CreateMetricsMiddleware(s.metrics, cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"usage":{"prompt_tokens":100,"completion_tokens":0}}`)
		}))
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"alias"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, want, gjson.GetBytes(w.Body.Bytes(), "usage.cost").Raw)
	}
	const url = "/api/models/settings/local%2Fchat-GGUF:Q5_K_M"
	require.Equal(t, "normalized", call("GET", url, "", 200).Get("priceMatch.source").String())
	preview := call("GET", "/api/pricing/market?model=local%2Fchat-GGUF:Q5_K_M", "", 200)
	require.Equal(t, "median", preview.Get("match.method").String())
	require.Len(t, preview.Get("match.contributors").Array(), 2)
	require.Len(t, preview.Get("quotes").Array(), 3)
	require.Len(t, call("GET", "/api/pricing/litellm", "", 200).Array(), 2)
	require.Equal(t, "api/other", s.metrics.prices.resolve(cfg, "remote/custom", priceSelection{}).Model)
	require.Equal(t, "missing", s.metrics.prices.resolve(cfg, "remote/gone", priceSelection{}).Source)
	infer("0.0001")
	refresh := func(input float64) {
		_, err := s.refreshPrices(t.Context(), 0, func(context.Context, pricing.Snapshot) (pricing.Snapshot, error) {
			return pricing.Snapshot{SyncedAt: time.Now(), Quotes: quotes(input)}, nil
		})
		require.NoError(t, err)
	}
	refresh(3)
	infer("0.0003")
	call("PUT", url, `{"label":"","seconds":null,"priceMapping":"missing"}`, 400)
	call("PUT", url, `{"label":"","seconds":null,"priceMapping":"api/other"}`, 204)
	infer("0.0004")
	call("PUT", url, `{"label":"","seconds":null,"pricing":{"input":0,"output":9}}`, 204)
	refresh(7)
	infer("0")
	stop()
	db, err = sqlite.New(path, "")
	require.NoError(t, err)
	s = open()
	defer stop()
	state := call("GET", url, "", 200)
	require.Equal(t, "manual", state.Get("priceMatch.source").String())
	require.Equal(t, "api/other", state.Get("priceMapping").String())
	require.Equal(t, 9.0, state.Get("pricing.output").Float())
	call("PUT", url, `{"label":"","seconds":null,"pricing":null}`, 204)
	infer("0.0004")
	call("PUT", url, `{"label":"","seconds":null,"priceMapping":""}`, 204)
	_, err = s.refreshPrices(t.Context(), 0, func(context.Context, pricing.Snapshot) (pricing.Snapshot, error) {
		return pricing.Snapshot{}, errors.New("offline")
	})
	require.Error(t, err)
	infer("0.0007")
	page, err := db.Activity().List(t.Context(), store.ActivityQuery{Order: "asc"})
	require.NoError(t, err)
	require.Len(t, page.Data, 6)
	for i, want := range []string{"0.0001", "0.0003", "0.0004", "0", "0.0004", "0.0007"} {
		require.Equal(t, want, page.Data[i].Cost.String())
	}
	stats, err := db.Activity().Stats(t.Context(), store.ActivityStatsQuery{})
	require.NoError(t, err)
	require.InDelta(t, 0.0019, stats.TotalCostUSD, 1e-12)
	require.Equal(t, id, stats.ModelCosts[0].Model)
}

func TestServer_CachedMarketLineage(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
priceSync:
  enabled: true
  strategy: median
  huggingFace: true
  families:
    chat-8b: provider/chat-8b
models:
  author/child-GGUF:
    cmd: fake --port ${PORT}
`))
	require.NoError(t, err)
	const id = "author/child-GGUF"
	db, err := sqlite.New("", "")
	require.NoError(t, err)
	defer db.Close()
	old := time.Now().UTC().Add(-48 * time.Hour)
	snap := pricing.Snapshot{
		SyncedAt: time.Now().UTC(),
		Parents:  map[string]string{id: "org/tuned", "org/tuned": "org/chat-8b"},
		Failed:   []string{"litellm"},
		Quotes:   []pricing.Quote{{Model: "provider/chat-8b", Source: "litellm", SyncedAt: old, Rates: pricing.Rates{Input: new(2.0), Output: new(3.0)}}},
	}
	require.NoError(t, db.SavePriceCatalog(t.Context(), snap))
	var b priceBook
	require.NoError(t, b.load(cfg, db))
	match := b.resolve(cfg, id, priceSelection{})
	require.Equal(t, "equivalent", match.Source)
	require.Equal(t, []string{"org/tuned", "org/chat-8b"}, match.Lineage)
	require.True(t, match.Stale)
	require.Equal(t, old, *match.SyncedAt)
	cfg.Pricing = map[string]pricing.Rates{id: {Input: new(0.0), Output: new(0.0)}}
	require.Equal(t, "configured", b.resolve(cfg, id, priceSelection{Mapping: "missing"}).Source)
	require.Equal(t, "manual", b.resolve(cfg, id, priceSelection{Manual: &snap.Quotes[0].Rates}).Source)
}

func TestAPI_ListModelsPricing(t *testing.T) {
	s := capServer(t, "chat", config.ModelConfig{Cmd: "serve", Aliases: []string{"alias"}})
	s.cfg.IncludeAliasesInList = true
	s.cfg.Models["unpriced"] = config.ModelConfig{Cmd: "serve"}
	s.cfg.Pricing = map[string]pricing.Rates{"chat": {Input: new(0.15), Output: new(0.5), CacheRead: new(0.03)}}
	for _, path := range []string{"/models", "/v1/models"} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 200, w.Code)
		data := gjson.GetBytes(w.Body.Bytes(), "data").Array()
		require.Len(t, data, 3)
		for _, m := range data[:2] {
			require.JSONEq(t, `{"prompt":"0.00000015","completion":"0.0000005","input_cache_read":"0.00000003","input_cache_write":"0.00000015"}`, m.Get("pricing").Raw)
		}
		require.False(t, data[2].Get("pricing").Exists())
	}
	s.metrics.prices.selections.Store("chat", priceSelection{Manual: &pricing.Rates{Input: new(0.0), Output: new(0.0)}})
	require.Equal(t, "0", listModels(t, s)[0].Pricing["prompt"])
}
