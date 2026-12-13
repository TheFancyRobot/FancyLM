package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/hint"
	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/store"
	"github.com/TheFancyRobot/FancyLM/internal/store/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const costConfig = `
pricing:
  local/chat: {input: 2, output: 8, cacheRead: 0.5, cacheWrite: 3}
  free: {input: 0, output: 0}
models:
  local/chat:
    aliases: [alias]
    cmd: fake --port ${PORT}
  free:
    cmd: fake --port ${PORT}
`

func TestServer_RequestCost(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(costConfig))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	mm := newMetricsMonitor(logmon.NewGroup(io.Discard, true, true, true).ProxyLogs, 100, 0, st)
	defer mm.Close()
	const counts = `{"usage":{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":20,"cache_write_tokens":10}}}`
	call := func(id, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		handler := CreateMetricsMiddleware(mm, cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(status)
			w.(http.Flusher).Flush()
			io.WriteString(w, body[:len(body)/2])
			io.WriteString(w, body[len(body)/2:])
		}))
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"model":"`+id+`"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, status, w.Code)
		require.Equal(t, strconv.Itoa(w.Body.Len()), w.Result().Header.Get("Content-Length"))
		return w
	}
	w := call("alias", "/v1/chat/completions", counts, 200)
	require.Equal(t, "0.00022", w.Result().Header.Get("X-FancyLM-Response-Cost"))
	require.Equal(t, 0.00022, gjson.GetBytes(w.Body.Bytes(), "usage.cost").Float())
	w = call("local/chat", "/v1/embeddings", `{"usage":{"prompt_tokens":10,"cost":0.3}}`, 200)
	require.Equal(t, 0.3, gjson.GetBytes(w.Body.Bytes(), "usage.cost").Float())
	require.Equal(t, 0.00002, gjson.GetBytes(w.Body.Bytes(), "usage.fancylm_cost").Float())
	require.Equal(t, "0", call("free", "/v1/completions", counts, 200).Result().Header.Get("X-FancyLM-Response-Cost"))
	require.Equal(t, counts, call("unknown", "/v1/completions", counts, 200).Body.String())
	require.Equal(t, counts, call("alias", "/v1/completions", counts, 400).Body.String())
	for _, missing := range []string{`{"usage":{}}`, `{"usage":{"prompt_tokens":55}}`, `{"usage":{"prompt_tokens":1,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":2}}}`, `{"usage":{"prompt_tokens":-1,"completion_tokens":5}}`} {
		require.Equal(t, missing, call("alias", "/v1/completions", missing, 200).Body.String())
	}
	page, err := st.Activity().List(t.Context(), store.ActivityQuery{Sort: "cost", Order: "desc"})
	require.NoError(t, err)
	require.NotNil(t, page.Data[0].Cost)
	require.Equal(t, "0.00022", page.Data[0].Cost.String())
	require.Equal(t, 10, page.Data[0].Tokens.CacheWriteTokens)
	stats, err := st.Activity().Stats(t.Context(), store.ActivityStatsQuery{})
	require.NoError(t, err)
	require.Equal(t, 3, stats.PricedRequests)
	require.InDelta(t, 0.00024, stats.TotalCostUSD, 1e-12)
	require.Len(t, stats.ModelCosts, 2)
	require.Equal(t, "local/chat", stats.ModelCosts[0].Model)
}

func TestServer_StreamCost(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(costConfig))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	mm := newMetricsMonitor(logmon.NewGroup(io.Discard, true, true, true).ProxyLogs, 100, 0, st)
	defer mm.Close()
	for _, tc := range []struct{ path, first, last string }{
		{"/v1/chat/completions", `{"choices":[{"delta":{"content":"Hi"}}],"usage":null}`, `{"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":20,"cache_write_tokens":10}}}`},
		{"/v1/responses", `{"type":"response.created"}`, `{"type":"response.completed","response":{"usage":{"input_tokens":100,"output_tokens":5,"input_tokens_details":{"cached_tokens":20,"cache_write_tokens":10}}}}`},
		{"/v1/messages", `{"type":"message_start","message":{"usage":{"input_tokens":70,"cache_creation_input_tokens":10,"cache_read_input_tokens":20,"output_tokens":1}}}`, `{"type":"message_delta","usage":{"output_tokens":5}}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler := CreateMetricsMiddleware(mm, cfg)(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, tc.path == "/v1/chat/completions", gjson.GetBytes(b, "stream_options.include_usage").Bool())
				out.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				out.WriteHeader(200)
				first := "data: " + tc.first + "\r\n\r\n"
				io.WriteString(out, first)
				out.(http.Flusher).Flush()
				require.Equal(t, first, w.Body.String())
				for _, v := range []byte("data: " + tc.last + "\r\n\r\ndata: [DONE]\r\n\r\n") {
					_, err := out.Write([]byte{v})
					require.NoError(t, err)
				}
			}))
			req := httptest.NewRequest("POST", tc.path, strings.NewReader(`{"model":"local/chat","stream":true}`))
			req.Header.Set("Content-Type", "application/json")
			handler.ServeHTTP(w, req)
			require.Equal(t, 1, bytes.Count(w.Body.Bytes(), []byte(`"cost":0.00022`)), w.Body.String())
			require.True(t, strings.HasSuffix(w.Body.String(), "\r\n\r\ndata: [DONE]\r\n\r\n"))
		})
	}
	stats, err := st.Activity().Stats(t.Context(), store.ActivityStatsQuery{Model: "local/chat"})
	require.NoError(t, err)
	require.Equal(t, 3, stats.PricedRequests)
	require.InDelta(t, 0.00066, stats.TotalCostUSD, 1e-12)
}

func TestServer_PricingSettings(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(costConfig))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	start := func() *Server {
		s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
		require.NoError(t, err)
		return s
	}
	s := start()
	defer func() { s.Shutdown(time.Second) }()
	call := func(method, body string, status int) gjson.Result {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(method, "/api/models/settings/local%2Fchat", strings.NewReader(body)))
		require.Equal(t, status, w.Code, w.Body.String())
		return gjson.ParseBytes(w.Body.Bytes())
	}
	call("PUT", `{"label":"","seconds":null,"pricing":{"input":0,"output":1,"cacheRead":0}}`, 204)
	call("PUT", `{"label":"","seconds":null,"pricing":{"input":-1,"output":2}}`, 400)
	call("PUT", `{"label":"","seconds":null,"pricing":{"output":2}}`, 400)
	call("PUT", `{"label":"","seconds":null}`, 204)
	require.NoError(t, s.Shutdown(time.Second))
	s = start()
	result := call("GET", "", 200)
	require.Equal(t, int64(1), result.Get("pricing.output").Int())
	require.Equal(t, int64(8), result.Get("defaultPricing.output").Int())
	call("PUT", `{"label":"","seconds":null,"pricing":null}`, 204)
	require.False(t, call("GET", "", 200).Get("pricing").Exists())
	saved, err := st.ModelPricing(context.Background())
	require.NoError(t, err)
	require.Empty(t, saved)
}

func TestServer_PeerPricing(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !gjson.GetBytes(body, "stream_options.include_usage").Bool() {
			http.Error(w, "usage was not requested", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1,\"cost\":0.5,\"fancylm_cost\":0.000012}}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
pricing:
  remote/chat: {input: 2, output: 8}
peers:
  remote:
    proxy: ` + upstream.URL + `
    models: [chat]
`))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer s.Shutdown(time.Second)
	for _, name := range []string{"remote/chat", "chat"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"`+name+`","stream":true,"messages":[]}`))
		req.Header.Set("Content-Type", "application/json")
		s.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"cost":0.5`)
		require.Contains(t, w.Body.String(), `"fancylm_cost":0.000014`)
	}
	page, err := st.Activity().List(t.Context(), store.ActivityQuery{})
	require.NoError(t, err)
	raw, err := json.Marshal(page)
	require.NoError(t, err)
	var decoded store.ActivityPage
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Len(t, decoded.Data, 2)
	for _, row := range decoded.Data {
		require.Equal(t, "remote/chat", row.Model)
		require.NotNil(t, row.Cost)
		require.Equal(t, "0.000014", row.Cost.String())
	}
	stats := httptest.NewRecorder()
	s.ServeHTTP(stats, httptest.NewRequest("GET", "/api/metrics/stats?model=remote%2Fchat", nil))
	require.Equal(t, 0.000028, gjson.GetBytes(stats.Body.Bytes(), "total_cost").Float(), stats.Body.String())
}

func TestServer_PricingSnapshot(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(costConfig))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer s.Shutdown(time.Second)
	change := func(price string) {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("PUT", "/api/models/settings/local%2Fchat", strings.NewReader(`{"label":"","seconds":null,"pricing":`+price+`}`)))
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	}
	// Change the rates in the middle of the first request and clear them
	// during the second. Both requests must keep their original rates.
	for _, tc := range []struct{ next, cost string }{
		{`{"input":0.2,"output":1}`, "0.00001"},
		{"null", "0.0000012"},
		{"null", "0.00001"},
	} {
		handler := CreateMetricsMiddleware(s.metrics, cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			change(tc.next)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"usage":{"input_tokens":1,"output_tokens":1}}`)
		}))
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"alias"}`))
		r.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(w, r)
		require.Equal(t, tc.cost, w.Result().Header.Get("X-FancyLM-Response-Cost"))
	}
	stats, err := st.Activity().Stats(t.Context(), store.ActivityStatsQuery{})
	require.NoError(t, err)
	require.Equal(t, 3, stats.PricedRequests)
	require.Equal(t, 0.0000212, stats.TotalCostUSD)
}

func TestServer_PricingRespectsUsageOptOut(t *testing.T) {
	const body = `{"stream":true,"stream_options":{"include_usage":false}}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	require.NoError(t, includeStreamUsage(req, req.URL.Path))
	got, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, body, string(got))
}

func TestServer_LlamaCppPricing(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(costConfig))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	mm := newMetricsMonitor(logmon.NewGroup(io.Discard, true, true, true).ProxyLogs, 100, 0, st)
	defer mm.Close()
	for _, tc := range []struct{ path, file, media, cost string }{
		{"/v1/chat/completions", "chat_completion_stream.sse", "text/event-stream", "0.000444"},
		{"/infill", "infill.json", "application/json", "0.000082"},
	} {
		data, err := os.ReadFile("usage/testdata/llama-server/" + tc.file)
		require.NoError(t, err)
		handler := CreateMetricsMiddleware(mm, cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hint.From(r.Context()).Upstream = hint.LlamaServer
			w.Header().Set("Content-Type", tc.media)
			_, err := w.Write(data)
			require.NoError(t, err)
		}))
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(`{"model":"alias"}`))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(w, req)
		require.Contains(t, w.Body.String(), `"cost":`+tc.cost)
	}
	stats, err := st.Activity().Stats(t.Context(), store.ActivityStatsQuery{})
	require.NoError(t, err)
	require.Equal(t, 0.000526, stats.TotalCostUSD)
}

func TestServer_PricingSurvivesRestart(t *testing.T) {
	for _, mode := range []string{"persistent activity", "in-memory activity"} {
		t.Run(mode, func(t *testing.T) {
			cfg, err := config.LoadConfigFromReader(strings.NewReader(costConfig))
			require.NoError(t, err)
			cfg.MetricsMaxInMemory = 1
			path := filepath.Join(t.TempDir(), "catalog.sqlite")
			persistent := mode == "persistent activity"
			open := func() (*Server, *sqlite.Store) {
				t.Helper()
				activityPath := ""
				if persistent {
					activityPath = path
				}
				st, err := sqlite.New(activityPath, "")
				require.NoError(t, err)
				if !persistent {
					require.NoError(t, st.UseIdleFile(path))
				}
				s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
				require.NoError(t, err)
				return s, st
			}
			s, st := open()
			stop := func() {
				t.Helper()
				require.NoError(t, s.Shutdown(time.Second))
				require.NoError(t, st.Close())
			}
			save := func(prices string) {
				t.Helper()
				w := httptest.NewRecorder()
				s.ServeHTTP(w, httptest.NewRequest("PUT", "/api/models/settings/local%2Fchat", strings.NewReader(`{"label":"","seconds":null,"pricing":`+prices+`}`)))
				require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
			}
			infer := func(model, want string) {
				t.Helper()
				handler := CreateMetricsMiddleware(s.metrics, cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"usage":{"input_tokens":4,"output_tokens":2,"cache_read_input_tokens":2,"cache_creation_input_tokens":1}}`)
				}))
				req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"model":"`+model+`"}`))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				require.Equal(t, want, w.Result().Header.Get("X-FancyLM-Response-Cost"))
			}
			save(`{"input":1,"output":4,"cacheRead":0.5,"cacheWrite":2}`)
			infer("alias", "0.000015")
			infer("free", "0")
			infer("unknown", "")
			save(`{"input":2,"output":6,"cacheRead":0,"cacheWrite":5}`)
			stop()

			s, st = open()
			defer stop()
			stats, err := st.Activity().Stats(t.Context(), store.ActivityStatsQuery{})
			require.NoError(t, err)
			require.Equal(t, 2, stats.PricedRequests)
			require.Len(t, stats.ModelCosts, 2)
			require.Equal(t, 0.000015, stats.TotalCostUSD)
			page, err := st.Activity().List(t.Context(), store.ActivityQuery{Order: "asc"})
			require.NoError(t, err)
			if persistent {
				require.Len(t, page.Data, 3)
				require.Equal(t, "0.000015", page.Data[0].Cost.String())
				require.Equal(t, 1, page.Data[0].Tokens.CacheWriteTokens)
				require.Nil(t, page.Data[2].Cost)
			} else {
				require.Empty(t, page.Data)
			}
			infer("alias", "0.000025")
			stats, err = st.Activity().Stats(t.Context(), store.ActivityStatsQuery{Model: "local/chat"})
			require.NoError(t, err)
			require.Equal(t, 2, stats.PricedRequests)
			require.Len(t, stats.ModelCosts, 1)
			require.Equal(t, 0.00004, stats.TotalCostUSD)
		})
	}
}
