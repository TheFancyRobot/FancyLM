package server

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/router"
	"github.com/TheFancyRobot/FancyLM/internal/store/sqlite"
	"github.com/TheFancyRobot/FancyLM/internal/swaputil"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestServer_TopLevelAliasRetarget(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(w, r.Body)
	}))
	defer peer.Close()

	for _, tc := range []struct{ target, want string }{
		{"local", "local"}, {"remote/org/model", "org/model"},
	} {
		cfg, err := config.LoadConfigFromReader(strings.NewReader(fmt.Sprintf(`
models:
  local:
    cmd: echo ${PORT}
peers:
  remote:
    proxy: %s
    models: [org/model]
aliases:
  fancylm:text:large: %s
`, peer.URL, tc.target)))
		require.NoError(t, err)
		pr, err := router.NewPeer(cfg, logmon.NewGroup(io.Discard, true, true, true).ProxyLogs)
		require.NoError(t, err)
		t.Cleanup(func() { pr.Shutdown(0) })
		local := newStubRouter([]string{"local"}, "")
		local.serveHTTP = func(w http.ResponseWriter, r *http.Request) { io.Copy(w, r.Body) }
		s := newTestServerWithConfig(cfg, local, pr)
		t.Cleanup(func() { s.store.Close() })

		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"fancylm:text:large","messages":[]}`))
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.JSONEq(t, fmt.Sprintf(`{"model":%q,"messages":[]}`, tc.want), w.Body.String())
	}
}

func TestServer_TopLevelAliasRouting(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
models:
  local:
    cmd: echo ${PORT}
    filters:
      setParamsByID:
        variant: {temperature: 0.2}
aliases:
  simple: local
  fast: variant
  public: pick
selectors:
  pick:
    strategy: pin
    targets: [fast]
profiles:
  coding:
    pins: {simple: public}
`))
	require.NoError(t, err)
	local := newStubRouter([]string{"local"}, "")
	local.serveHTTP = func(w http.ResponseWriter, r *http.Request) {
		data, _ := swaputil.ReadContext(r.Context())
		require.Equal(t, "local", data.ModelID)
		switch r.URL.Path {
		case "/v1/audio/voices":
			require.Equal(t, "local", r.URL.Query().Get("model"))
		case "/v1/audio/transcriptions":
			require.Equal(t, "local", r.FormValue("model"))
			require.Equal(t, "en", r.FormValue("language"))
		case "/v1/chat/completions":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, "variant", gjson.GetBytes(body, "model").String())
			require.Equal(t, 0.2, gjson.GetBytes(body, "temperature").Float())
		default:
			require.Equal(t, "/custom", r.URL.Path)
		}
		w.WriteHeader(200)
	}
	s := newTestServerWithConfig(cfg, local, newStubRouter(nil, ""))
	defer s.store.Close()
	check := func(req *http.Request) {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		require.Equal(t, 200, w.Code, w.Body.String())
	}
	check(httptest.NewRequest("GET", "/v1/audio/voices?model=simple", nil))
	check(httptest.NewRequest("GET", "/upstream/simple/custom", nil))
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	require.NoError(t, form.WriteField("model", "simple"))
	require.NoError(t, form.WriteField("language", "en"))
	require.NoError(t, form.Close())
	req := httptest.NewRequest("POST", "/v1/audio/transcriptions", &buf)
	req.Header.Set("Content-Type", form.FormDataContentType())
	check(req)
	_, err = s.setActiveProfile("coding")
	require.NoError(t, err)
	check(httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"simple"}`)))
}

func TestServer_TopLevelAliasListings(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
models:
  local:
    cmd: echo ${PORT}
    aliases: [short]
    capabilities: {context: 8192}
  hidden:
    cmd: echo ${PORT}
    unlisted: true
peers:
  remote:
    proxy: http://example.com
selectors:
  pick:
    strategy: pin
    targets: [local]
aliases:
  chat: local
  second: short
  vision: remote/vision
  auto: pick
  secret: hidden
`))
	require.NoError(t, err)
	s := newTestServerWithConfig(cfg, newStubRouter(nil, ""), newStubRouter(nil, ""))
	defer s.store.Close()
	require.Len(t, listModels(t, s), 2)
	s.cfg.IncludeAliasesInList = true
	require.Len(t, listModels(t, s), 6)
	cfg.SetDiscoveredPeerModels("remote", []config.DiscoveredPeerModel{{ID: "vision", Record: map[string]any{"context_length": 4096}}})
	records := map[string]modelRecord{}
	for _, rec := range listModels(t, s) {
		records[rec.ID] = rec
	}
	require.Len(t, records, 8)
	require.NotContains(t, records, "secret")
	for name, target := range map[string]string{"chat": "local", "second": "local", "short": "local", "auto": "pick", "vision": "remote/vision"} {
		require.Contains(t, records, name)
		meta := records[name].Meta["fancylm"].(map[string]any)
		require.Equal(t, "alias", meta["type"])
		require.Equal(t, target, meta["modelID"])
		require.Equal(t, records[target].ContextLength, records[name].ContextLength)
		require.Equal(t, records[target].Status, records[name].Status)
	}
	require.Equal(t, "model", records["local"].Meta["fancylm"].(map[string]any)["type"])
}

func changeAlias(t *testing.T, s *Server, body string, want int) {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/aliases", strings.NewReader(body)))
	require.Equal(t, want, w.Code, w.Body.String())
}

func TestServer_EditAliasesWhileServing(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
models:
  a:
    cmd: echo ${PORT}
  b:
    cmd: echo ${PORT}
aliases:
  chat: a
`))
	require.NoError(t, err)
	started := make(chan struct{})
	resume := make(chan struct{})
	local := newStubRouter([]string{"a", "b"}, "")
	local.serveHTTP = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test") == "wait" {
			close(started)
			<-resume
		}
		data, _ := swaputil.ReadContext(r.Context())
		_, _ = io.WriteString(w, data.ModelID)
	}
	s := newTestServerWithConfig(cfg, local, newStubRouter(nil, ""))
	defer s.store.Close()
	request := func(name string, wait bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q}`, name)))
		if wait {
			r.Header.Set("X-Test", "wait")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- request("chat", true) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach local worker")
	}
	changeAlias(t, s, `{"before":{"name":"chat","target":"a"},"after":{"name":"chat","target":"b"}}`, 200)
	second := request("chat", false)
	close(resume)
	require.Equal(t, "a", (<-first).Body.String())
	require.Equal(t, "b", second.Body.String())
	require.Equal(t, "a", cfg.ModelAliases["chat"])
	changeAlias(t, s, `{"before":{"name":"chat","target":"a"}}`, 409)
	changeAlias(t, s, `{"before":{"name":"chat","target":"b"},"after":{"name":"fast/chat","target":"a"}}`, 200)
	require.Equal(t, 404, request("chat", false).Code)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/upstream/fast/chat/custom", nil))
	require.Equal(t, "a", w.Body.String())
	changeAlias(t, s, `{"before":{"name":"fast/chat","target":"a"}}`, 200)
	require.Equal(t, 404, request("fast/chat", false).Code)
}

func TestServer_AliasSettingsSurviveRestart(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
models:
  a:
    cmd: echo ${PORT}
  b:
    cmd: echo ${PORT}
    aliases: [variant]
aliases:
  chat: a
  code: b
  fixed: a
selectors:
  select:
    strategy: warm
    targets: [fixed]
`))
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "settings.db")
	open := func() *Server {
		st, err := sqlite.New("", "")
		require.NoError(t, err)
		require.NoError(t, st.UseIdleFile(path))
		s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
		require.NoError(t, err)
		return s
	}
	stop := func(s *Server) {
		require.NoError(t, s.Shutdown(time.Second))
		require.NoError(t, s.store.Close())
	}
	s := open()
	changeAlias(t, s, `{"after":{"name":"fancylm:text:large","target":"select"}}`, 200)
	changeAlias(t, s, `{"before":{"name":"chat","target":"a"},"after":{"name":"chat","target":"variant"}}`, 200)
	changeAlias(t, s, `{"before":{"name":"code","target":"b"}}`, 200)
	for _, body := range []string{
		`{"after":{"name":"chat","target":"a"}}`,
		`{"before":{"name":"fixed","target":"a"},"after":{"name":"chat","target":"a"}}`,
	} {
		changeAlias(t, s, body, 409)
	}
	for _, body := range []string{
		`{}`,
		`{"after":{"name":"new","target":"absent"}}`,
		`{"after":{"name":"bad\nname","target":"a"}}`,
		`{"after":{"name":"variant","target":"a"}}`,
		`{"after":{"name":"a","target":"b"}}`,
		`{"before":{"name":"fixed","target":"a"}}`,
		`{"before":{"name":"fixed","target":"a"},"after":{"name":"fixed","target":"select"}}`,
	} {
		changeAlias(t, s, body, 400)
	}
	stop(s)
	s = open()
	defer stop(s)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/api/aliases", nil))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"fancylm:text:large":"select","chat":"variant","fixed":"a"}`, gjson.Get(w.Body.String(), "aliases").Raw)
	require.JSONEq(t, `{"chat":"a","code":"b","fixed":"a"}`, gjson.Get(w.Body.String(), "defaults").Raw)
	changeAlias(t, s, `{"after":{"name":"code","target":"b"}}`, 200)
	changeAlias(t, s, `{"before":{"name":"chat","target":"variant"},"after":{"name":"chat","target":"a"}}`, 200)
	edits, err := s.store.ModelAliasEdits(t.Context())
	require.NoError(t, err)
	require.Equal(t, map[string]string{"fancylm:text:large": "select"}, edits)
}

func TestServer_AliasRestoreSwappedSelectorTargets(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
models:
  a:
    cmd: echo ${PORT}
  b:
    cmd: echo ${PORT}
aliases:
  first: a
  second: b
selectors:
  chat:
    strategy: fit
    targets: [first, second]
`))
	require.NoError(t, err)
	s := newTestServerWithConfig(cfg, newStubRouter(nil, ""), newStubRouter(nil, ""))
	defer s.store.Close()
	edits := map[string]string{"first": "b", "second": "a"}
	s.restoreAliases(edits)
	require.Equal(t, edits, s.aliasConfig().ModelAliases)
	s.restoreAliases(map[string]string{"first": "b", "second": "a", "stale": "missing"})
	require.Equal(t, edits, s.aliasConfig().ModelAliases)
	s.restoreAliases(map[string]string{"new": "a", "stale": "missing"})
	require.Equal(t, map[string]string{"first": "a", "second": "b", "new": "a"}, s.aliasConfig().ModelAliases)
}
