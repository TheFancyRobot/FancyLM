package server

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/router"
	"github.com/TheFancyRobot/FancyLM/internal/store/sqlite"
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

type upstreamStatusTestRouter struct {
	router.LocalRouter
	engine string
}

func (r *upstreamStatusTestRouter) ModelRuntime(id string) router.ModelRuntime {
	runtime := r.LocalRouter.ModelRuntime(id)
	runtime.Engine = r.engine
	return runtime
}

func TestProxy_UpstreamStatusDoesNotKeepWorkerLoaded(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("test requires sleep")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	cfg, err := config.LoadConfigFromReader(strings.NewReader("models:\n  chat:\n    cmd: sleep 30\n    proxy: " + upstream.URL + "\n    ttl: 2\n"))
	require.NoError(t, err)
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer s.Shutdown(time.Second)
	local := &upstreamStatusTestRouter{LocalRouter: s.local, engine: "polystrata"}
	s.local = local

	request := func(method, path string) int {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w.Code
	}
	const metricsPath = "/upstream/chat/metrics"
	const mcpPath = "/upstream/chat/mcp"
	require.Equal(t, http.StatusConflict, request(http.MethodGet, metricsPath))
	require.Equal(t, http.StatusConflict, request(http.MethodGet, mcpPath))
	require.Equal(t, http.StatusOK, request(http.MethodPost, mcpPath))
	deadline := s.local.ModelRuntime("chat").ExpiresAt
	require.NotNil(t, deadline)
	require.Equal(t, http.StatusOK, request(http.MethodGet, metricsPath))
	require.Equal(t, http.StatusOK, request(http.MethodHead, metricsPath))
	require.Equal(t, http.StatusOK, request(http.MethodGet, mcpPath))
	require.Equal(t, http.StatusOK, request(http.MethodHead, mcpPath))
	require.Equal(t, deadline, s.local.ModelRuntime("chat").ExpiresAt)
	require.Eventually(t, func() bool {
		request(http.MethodGet, metricsPath)
		request(http.MethodGet, mcpPath)
		return len(s.local.RunningModels()) == 0
	}, 5*time.Second, 100*time.Millisecond)
	require.Equal(t, http.StatusConflict, request(http.MethodGet, metricsPath))
	require.Equal(t, http.StatusConflict, request(http.MethodGet, mcpPath))
	local.engine = "llama.cpp"
	require.Equal(t, http.StatusOK, request(http.MethodGet, mcpPath))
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

func TestServer_ModelEngineSettings(t *testing.T) {
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
engines:
  hip: {type: llama.cpp, image: private-image}
  vk: {type: llama.cpp, image: other-image}
  fast: {type: vllm, image: fast-image}
models:
  owner/chat:
    placement: {engine: hip, path: /chat.gguf}
  second:
    placement: {path: /second.gguf}
`))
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
	defer func() { require.NoError(t, s.Shutdown(time.Second)) }()
	save := func(body string, status int) {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/models/settings/owner%2Fchat", strings.NewReader(body)))
		require.Equal(t, status, w.Code, w.Body.String())
	}
	check := func(engine, override string) {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/placement", nil))
		require.Equal(t, 200, w.Code)
		require.NotContains(t, w.Body.String(), "private-image")
		m := gjson.Get(w.Body.String(), "models.owner/chat")
		require.Equal(t, "hip", m.Get("defaultEngine").String())
		require.Equal(t, engine, m.Get("engine").String())
		require.Equal(t, override, m.Get("engineOverride").String())
		require.Equal(t, "llama.cpp", s.local.ModelRuntime("second").Engine)
	}
	check("hip", "")
	save(`{"label":"","seconds":null,"engine":"vk"}`, 204)
	save(`{"label":"edited","seconds":30}`, 204)
	for _, bad := range []string{`"unknown"`, `"fast"`, `"arbitrary/image:tag"`, `42`} {
		save(`{"label":"invalid","seconds":20,"engine":`+bad+`}`, 400)
	}
	check("vk", "vk")
	require.NoError(t, s.Shutdown(time.Second))
	s = start()
	check("vk", "vk")
	require.Equal(t, "edited", s.modelName("owner/chat", ""))
	require.Equal(t, 30, s.local.ModelRuntime("owner/chat").Seconds)
	save(`{"label":"","seconds":null,"engine":null}`, 204)
	check("hip", "")
	saved, err := st.ModelEngines(t.Context())
	require.NoError(t, err)
	require.Empty(t, saved)
	save(`{"label":"","seconds":null,"engine":"vk"}`, 204)
	require.NoError(t, s.Shutdown(time.Second))
	delete(cfg.Engines, "vk")
	s = start()
	check("hip", "")
}

func TestServer_DeferredEngineSwitch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Docker fixture requires an executable script")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("Docker fixture requires python3")
	}
	// The probe passes its image to the worker, which reports both identities
	// and its PID on each request. No Docker daemon or physical GPU is needed.
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(`#!/usr/bin/env python3
import json, os, sys
from http.server import BaseHTTPRequestHandler, HTTPServer

args = sys.argv
if args[1] in ("container", "image"):
    print(args[-1])
elif args[1] == "run":
    image = args[args.index("--") + 1]
    frame = json.loads(sys.stdin.readline())
    if "io.fancylm.role=probe" in args:
        port = json.loads(frame["input"])["port"]
        print(json.dumps({"argv": ["serve", image, str(port)], "needs": {"sim:0": 1}}))
    else:
        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps({"probe": args[-2], "worker": image, "pid": os.getpid()}).encode())
            do_POST = do_GET
        HTTPServer(("127.0.0.1", int(args[-1])), Handler).serve_forever()
`), 0755))
	cfg, err := config.LoadConfigFromReader(strings.NewReader(`
healthCheckTimeout: 5
gpuPlacement: {waitSeconds: 5}
engines:
  hip: {type: llama.cpp, image: rocm-image}
  vk: {type: llama.cpp, image: vulkan-image}
models:
  chat:
    placement: {engine: hip, path: /chat.gguf}
`))
	require.NoError(t, err)
	// Substitute deterministic inventory after validating the physical catalog.
	cfg.GPUPlacement.SimulatedGPUs = []int{8192}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	m := cfg.Models["chat"]
	m.Proxy = "http://" + listener.Addr().String()
	cfg.Models["chat"] = m
	require.NoError(t, listener.Close())
	st, err := sqlite.New("", "")
	require.NoError(t, err)
	defer st.Close()
	s, err := New(cfg, logmon.NewGroup(io.Discard, true, true, true), nil, st, BuildInfo{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer s.Shutdown(time.Second)
	request := func(method, path, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		s.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	infer := func(engine, image string) int64 {
		t.Helper()
		result := gjson.Parse(request("POST", "/v1/completions", `{"model":"chat","prompt":"Hi"}`, 200))
		require.Equal(t, image, result.Get("probe").String())
		require.Equal(t, image, result.Get("worker").String())
		require.Equal(t, engine, s.local.ModelRuntime("chat").Engine)
		require.Positive(t, result.Get("pid").Int())
		return result.Get("pid").Int()
	}
	hip := infer("hip", "rocm-image")
	request("PUT", "/api/models/settings/chat", `{"label":"","seconds":null,"engine":"vk"}`, 204)
	require.Equal(t, "vk", s.local.ModelRuntime("chat").EngineOverride)
	require.Equal(t, hip, infer("hip", "rocm-image"))
	request("POST", "/api/models/unload/chat", "", 200)
	vk := infer("vk", "vulkan-image")
	request("PUT", "/api/models/settings/chat", `{"label":"","seconds":null,"engine":null}`, 204)
	require.Empty(t, s.local.ModelRuntime("chat").EngineOverride)
	require.Equal(t, vk, infer("vk", "vulkan-image"))
	request("POST", "/api/models/unload/chat", "", 200)
	infer("hip", "rocm-image")
}

func TestServer_PolyStrataSettings(t *testing.T) {
	testStrataSettings(t, "polystrata")
}

func TestServer_XolotlSettings(t *testing.T) {
	testStrataSettings(t, "xolotl")
}

func testStrataSettings(t *testing.T, engine string) {
	t.Helper()
	cfg, err := config.LoadConfigFromReader(strings.NewReader(strings.ReplaceAll(`
startPort: 18100
gpuPlacement:
  devices:
    polystrata: {a: "0", b: "1", c: "2"}
models:
  chat:
    placement:
      engine: polystrata
      executable: /opt/server.py
      path: /opt/profile.json
      context: 16384
      gpuCount: 3
  other:
    cmd: fake --port ${PORT}
`, "polystrata", engine)))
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
	save := func(id, extra string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/models/settings/"+id, strings.NewReader(`{"label":"","seconds":null`+extra+"}")))
		require.Equal(t, code, w.Code, w.Body.String())
	}
	require.Equal(t, engine, s.local.ModelRuntime("chat").SplitEngine)
	require.Equal(t, 3, s.local.ModelRuntime("chat").PolyStrataDefault.GPUCount)
	require.Nil(t, s.local.ModelRuntime("other").PolyStrataDefault)
	save("other", `,"polystrata":{}`, 400)
	save("chat", `,"polystrata":{"gpuCount":3,"minGpuCount":2,"vramMiB":29000}`, 204)
	for _, bad := range []string{`{"gpuCount":4}`, `{"gpuCount":1,"minGpuCount":2}`, `{"vramMiB":-1}`, `{"gpuCount":1.5}`, `{"unknown":1}`} {
		save("chat", `,"polystrata":`+bad, 400)
	}
	save("chat", "", 204)
	require.NoError(t, s.Shutdown(time.Second))
	s = start()
	require.Equal(t, &config.PolyStrataSplit{GPUCount: 3, MinGPUCount: 2, VRAMMiB: 29000}, s.local.ModelRuntime("chat").PolyStrataOverride)
	save("chat", `,"polystrata":{}`, 204)
	require.Equal(t, &config.PolyStrataSplit{}, s.local.ModelRuntime("chat").PolyStrataOverride)
	save("chat", `,"polystrata":null`, 204)
	require.Nil(t, s.local.ModelRuntime("chat").PolyStrataOverride)
	require.Equal(t, 3, cfg.Models["chat"].Placement.GPUCount)
	saved, err := st.PolyStrataOverrides(t.Context())
	require.NoError(t, err)
	require.Empty(t, saved)
}
