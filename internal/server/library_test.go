package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mostlygeek/llama-swap/internal/config"
	"github.com/mostlygeek/llama-swap/internal/logmon"
	"github.com/mostlygeek/llama-swap/internal/store/sqlite"
	"github.com/stretchr/testify/require"
)

func TestServer_ModelSettingsSurviveRebuild(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader("models:\n  owner/chat:\n    cmd: fake --port ${PORT}\n    name: Original\n    ttl: 31\n"))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	makeServer := func() *Server {
		s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
		require.NoError(t, err)
		return s
	}
	save := func(s *Server, body string, status int) {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/models/settings/owner%2Fchat", strings.NewReader(body)))
		require.Equal(t, status, w.Code, w.Body.String())
	}
	check := func(s *Server, name string, seconds int) {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", "/v1/models", nil))
		require.Contains(t, w.Body.String(), `"id":"owner/chat"`)
		require.Contains(t, w.Body.String(), `"name":"`+name+`"`)
		require.Equal(t, name, s.modelStatus()[0].Name)
		require.Equal(t, seconds, s.local.ModelRuntime("owner/chat").Seconds)
		require.Empty(t, s.local.RunningModels())
	}
	s := makeServer()
	save(s, `{"label":"My label","seconds":19}`, 204)
	save(s, `{"label":"Lost?"}`, 400)
	save(s, `{"label":"Lost?","seconds":0}`, 400)
	check(s, "My label", 19)
	require.NoError(t, s.Shutdown(time.Second))
	s = makeServer()
	defer s.Shutdown(time.Second)
	check(s, "My label", 19)
	save(s, `{"label":"","seconds":null}`, 204)
	check(s, "Original", 31)
}
