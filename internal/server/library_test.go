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
	"github.com/tidwall/gjson"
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
	save(s, `{"label":"Lost?","seconds":-1}`, 400)
	check(s, "My label", 19)
	require.NoError(t, s.Shutdown(time.Second))
	s = makeServer()
	defer s.Shutdown(time.Second)
	check(s, "My label", 19)
	save(s, `{"label":"","seconds":null}`, 204)
	check(s, "Original", 31)
}

func TestServer_GlobalIdleTimeout(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
models:
  inherited:
    cmd: fake --port ${PORT}
  pinned:
    cmd: fake --port ${PORT}
    ttl: 0
  timed:
    cmd: fake --port ${PORT}
    ttl: 23
`))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	makeServer := func() *Server {
		s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
		require.NoError(t, err)
		return s
	}
	s := makeServer()
	defer func() { s.Shutdown(time.Second) }()
	request := func(method, path, body string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		require.Equal(t, status, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	check := func(id string, seconds int, source string) {
		t.Helper()
		model := gjson.Get(request("GET", "/api/placement", "", 200), "models."+id)
		require.EqualValues(t, seconds, model.Get("seconds").Int())
		require.Equal(t, source, model.Get("source").String())
	}

	const global = "/api/settings/idle-timeout"
	require.JSONEq(t, `{"defaultSeconds":300,"override":null}`, request("GET", global, "", 200))
	check("inherited", 300, "default")
	check("pinned", 0, "model")
	request("PUT", global, `{"seconds":0}`, 204)
	check("inherited", 0, "default")
	check("timed", 23, "model")
	request("PUT", "/api/models/settings/timed", `{"label":"","seconds":0}`, 204)
	require.NoError(t, s.Shutdown(time.Second))
	s = makeServer()
	require.JSONEq(t, `{"defaultSeconds":300,"override":0}`, request("GET", global, "", 200))
	check("inherited", 0, "default")
	check("timed", 0, "override")
	for _, body := range []string{`{}`, `{"seconds":-1}`, `{"seconds":1.5}`, `{"seconds":2147483648}`} {
		request("PUT", global, body, 400)
	}
	request("PUT", global, `{"seconds":12}`, 204)
	check("inherited", 12, "default")
	check("pinned", 0, "model")
	check("timed", 0, "override")
	request("PUT", "/api/models/idle-timeout/timed", `{"seconds":null}`, 204)
	check("timed", 23, "model")
	request("PUT", global, `{"seconds":null}`, 204)
	check("inherited", 300, "default")
}

func TestServer_ThinkingTagOverrides(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
suppressThinkingTags: false
models:
  owner/chat:
    cmd: fake --port ${PORT}
    aliases: [chat]
    filters:
      banTokensWhenThinkingOff: [248068]
  forced:
    cmd: fake --port ${PORT}
    suppressThinkingTags: true
    filters:
      banTokensWhenThinkingOff: [156903]
  unsupported:
    cmd: fake --port ${PORT}
`))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	makeServer := func() *Server {
		s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
		require.NoError(t, err)
		return s
	}
	s := makeServer()
	defer func() { s.Shutdown(time.Second) }()
	request := func(method, path, body string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		require.Equal(t, status, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	checkBias := func(model, want string) {
		t.Helper()
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"`+model+`","chat_template_kwargs":{"enable_thinking":false},"logit_bias":{"9":1}}`))
		r.Header.Set("Content-Type", "application/json")
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.JSONEq(t, want, gjson.GetBytes(body, "logit_bias").Raw)
			w.WriteHeader(http.StatusNoContent)
		})
		CreateFilterMiddleware(cfg, st)(next).ServeHTTP(rec, r)
		require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	}

	const globalPath = "/api/settings/thinking-tags"
	const modelPath = "/api/models/settings/owner%2Fchat"
	checkBias("chat", `{"9":1}`)
	checkBias("forced", `{"9":1,"156903":false}`)
	request(http.MethodPut, globalPath, `{"enabled":true}`, 204)
	checkBias("chat", `{"9":1,"248068":false}`)
	checkBias("unsupported", `{"9":1}`)
	request(http.MethodPut, modelPath, `{"label":"", "seconds":null, "suppressThinkingTags":false}`, 204)
	request(http.MethodPut, modelPath, `{"label":"Edited by an older client", "seconds":null}`, 204)
	require.NoError(t, s.Shutdown(time.Second))
	s = makeServer()
	settings := request(http.MethodGet, modelPath, "", 200)
	require.JSONEq(t, `{"available":true,"enabled":false,"defaultEnabled":true,"override":false}`, settings)
	checkBias("chat", `{"9":1}`)
	request(http.MethodPut, "/api/models/settings/unsupported", `{"label":"", "seconds":null, "suppressThinkingTags":true}`, 400)
	request(http.MethodPut, modelPath, `{"label":"", "seconds":null, "suppressThinkingTags":null}`, 204)
	checkBias("chat", `{"9":1,"248068":false}`)
	request(http.MethodPut, globalPath, `{"enabled":null}`, 204)
	checkBias("chat", `{"9":1}`)
}
