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
			{Model: "api/chat", Rates: pricing.Rates{Input: new(input), Output: new(2.0)}},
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
	require.Equal(t, "api/chat", call("GET", "/api/pricing/litellm?model=local%2Fchat-GGUF:Q5_K_M", "", 200).Get("match.model").String())
	require.Equal(t, "api/other", s.metrics.prices.resolve(cfg, "remote/custom", priceSelection{}).Model)
	require.Equal(t, "missing", s.metrics.prices.resolve(cfg, "remote/gone", priceSelection{}).Source)
	infer("0.0001")
	refresh := func(input float64) {
		_, err := s.refreshPrices(t.Context(), 0, func(context.Context) ([]pricing.Quote, error) { return quotes(input), nil })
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
	_, err = s.refreshPrices(t.Context(), 0, func(context.Context) ([]pricing.Quote, error) { return nil, errors.New("offline") })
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
