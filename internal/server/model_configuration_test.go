package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/TheFancyRobot/FancyLM/internal/store"
	"github.com/TheFancyRobot/FancyLM/internal/store/sqlite"
	"github.com/stretchr/testify/require"
)

func TestServer_ModelConfiguration(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader("models:\n  owner/chat:\n    placement: {engine: polystrata, path: /run.json, executable: /serve.py, context: 16384}\n"))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer s.Shutdown(time.Second)
	s.EditLibrary = func(ctx context.Context, origin *Server, lib *modellibrary.Library) error {
		require.Same(t, s, origin)
		return st.SaveModelLibrary(ctx, *lib)
	}
	request := func(key, body string, status int) string {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPut
		}
		r := httptest.NewRequest(method, "/api/models/configuration/owner%2Fchat", strings.NewReader(body))
		r.Header.Set("X-FancyLM-Model-Editor-Key", key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		return w.Body.String()
	}
	const advanced = `{"overrides":{"advanced":"env: [PRIVATE=value]"},"updateAdvanced":true}`
	request("", advanced, 403)
	s.ModelEditorKey = "test-only"
	request("wrong", advanced, 403)
	request("", `{"overrides":{"advanced":"cmd: fake"}}`, 403)
	request("", `{"overrides":{"cmd":"fake"}}`, 400)
	request("test-only", advanced, 204)
	request("", `{"overrides":{"context":131072}}`, 204)
	view := request("", "", 200)
	require.NotContains(t, view, "PRIVATE")
	require.NotContains(t, view, "parallel")
	require.Contains(t, view, `"context":131072`)
	require.Contains(t, request("test-only", "", 200), "PRIVATE")
	s.EditLibrary = func(context.Context, *Server, *modellibrary.Library) error { return ErrCatalogBusy }
	request("", `{"overrides":{}}`, 409)
	require.Contains(t, request("", "", 200), `"context":131072`)
}

func TestServer_PolyStrataTwoSlotSettings(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
gpuPlacement:
  devices:
    polystrata: {a: "0", b: "1"}
models:
  qwen4:
    placement:
      engine: polystrata
      executable: /opt/server.py
      path: /opt/qwen4.json
      parallel: 2
      gpuCount: 1
`))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	require.NoError(t, st.SaveModelSettings(t.Context(), "qwen4", store.ModelSettings{
		UpdatePolyStrata: true,
		PolyStrata:       &config.PolyStrataSplit{GPUCount: 2},
	}))
	start := func() *Server {
		t.Helper()
		s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, s.Shutdown(time.Second)) })
		return s
	}
	s := start()
	require.Nil(t, s.local.ModelRuntime("qwen4").PolyStrataOverride)
	for _, tc := range []struct {
		split string
		want  int
	}{
		{`{"gpuCount":2}`, http.StatusBadRequest},
		{`{"minGpuCount":2}`, http.StatusBadRequest},
		{`{"gpuCount":1,"vramMiB":26000}`, http.StatusNoContent},
	} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/models/settings/qwen4",
			strings.NewReader(`{"label":"","seconds":null,"polystrata":`+tc.split+`}`)))
		require.Equal(t, tc.want, w.Code, w.Body.String())
	}
	require.NoError(t, s.Shutdown(time.Second))
	s = start()
	require.Equal(t, &config.PolyStrataSplit{GPUCount: 1, VRAMMiB: 26000}, s.local.ModelRuntime("qwen4").PolyStrataOverride)
}
