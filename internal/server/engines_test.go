package server

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/store/sqlite"
	"github.com/stretchr/testify/require"
)

func TestServer_Engines(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake Docker requires POSIX shell")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ACTIONS", filepath.Join(dir, "actions"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(`#!/bin/sh
case "$2" in
inspect) echo sha256:abc ;;
pull|rm) echo "$*" >> "$ACTIONS" ;;
*) exit 1 ;;
esac
`), 0700))
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
gpuPlacement:
  docker:
    llama.cpp:
      image: registry/test:gpu
models:
  chat:
    placement: {engine: llama.cpp, path: /models/chat.gguf}
`))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer s.Shutdown(time.Second)
	s.ModelEditorKey = "owner"
	request := func(key, body string, code int) string {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "/api/engines", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-FancyLM-Model-Editor-Key", key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		require.Equal(t, code, w.Code, w.Body.String())
		return w.Body.String()
	}
	inventory := request("", "", 200)
	require.Contains(t, inventory, `"models":["chat"]`)
	require.Contains(t, inventory, `"state":"installed"`)
	pull := `{"name":"llama.cpp","action":"pull","imageID":"sha256:abc"}`
	request("", pull, 403)
	request("owner", `{"name":"other","action":"pull"}`, 400)
	request("owner", `{"name":"llama.cpp","action":"pull","image":"other"}`, 400)
	request("owner", `{"name":"llama.cpp","action":"pull","imageID":"old"}`, 409)
	request("owner", strings.Replace(pull, "pull", "remove", 1), 409)
	request("owner", pull, 202)
	require.Eventually(t, func() bool { _, failure, busy := s.engineJob.status(false); return !busy && failure == "" }, time.Second, 10*time.Millisecond)
	actions, err := os.ReadFile(os.Getenv("ACTIONS"))
	require.NoError(t, err)
	require.Equal(t, "image pull -- registry/test:gpu\n", string(actions))
}
