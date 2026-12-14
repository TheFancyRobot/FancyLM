package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/TheFancyRobot/FancyLM/internal/polystrata"
	"github.com/TheFancyRobot/FancyLM/internal/store/sqlite"
	"github.com/stretchr/testify/require"
)

func TestServer_PolyStrataLifecycleGuards(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader("models:\n  chat:\n    cmd: echo ${PORT}\n"))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer s.Shutdown(time.Second)
	s.ModelEditorKey = "owner"
	s.EditLibrary = func(ctx context.Context, origin *Server, lib *modellibrary.Library) error {
		return st.SaveModelLibrary(ctx, *lib)
	}
	request := func(key, origin, body string, code int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/polystrata", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-FancyLM-Model-Editor-Key", key)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		require.Equal(t, code, w.Code, w.Body.String())
	}
	request("", "", `{"action":"install"}`, 403)
	request("owner", "https://third.example", `{"action":"install"}`, 403)
	request("owner", "", `{"action":"install","image":"untrusted"}`, 400)
	request("owner", "", `{"action":"install"}`, 409)
	lib := modellibrary.Library{PolyStrata: &polystrata.Runtime{Volume: "fancylm-strata-test", Bindings: map[string]string{"gone": "/missing"}}}
	require.NoError(t, st.SaveModelLibrary(t.Context(), lib))
	request("owner", "", `{"action":"remove"}`, 409)
	request("owner", "", `{"action":"enable","model":"chat"}`, 400)
	request("owner", "", `{"action":"disable","model":"gone"}`, 204)
	got, err := st.ModelLibrary(t.Context())
	require.NoError(t, err)
	require.Empty(t, got.PolyStrata.Bindings)
}

func TestServer_InspectSeparateMounts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses executable script")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(`#!/usr/bin/env python3
import json,sys
assert sum(arg.endswith(":/models:ro") for arg in sys.argv)==1
print(json.dumps({m["key"]:{"shards":4} for m in json.load(sys.stdin)["models"]}))
`), 0700))
	models := []setupModel{{Model: polystrata.Candidate("one", "/models/model.gguf"), Mount: "/one:/models:ro"}, {Model: polystrata.Candidate("two", "/models/model.gguf"), Mount: "/two:/models:ro"}}
	require.NoError(t, inspectSetup(t.Context(), &polystrata.Runtime{Volume: "test"}, models))
	for _, m := range models {
		require.Equal(t, 4, m.Files.Shards)
	}
}
