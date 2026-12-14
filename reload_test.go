package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/swaputil"
	"github.com/stretchr/testify/require"
)

func TestReload_CanceledWaiterAndControlRequests(t *testing.T) {
	gate := newReloadGate()
	resume, err := gate.drain(t.Context())
	require.NoError(t, err)
	var seen []string
	handler := gate.wrap(func(w http.ResponseWriter, r *http.Request) { seen = append(seen, r.URL.Path) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	handler(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "POST", "/v1/chat/completions", nil))
	handler(httptest.NewRecorder(), httptest.NewRequest("GET", "/health", nil))
	handler(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/inflight/123/cancel", nil))
	resume()
	handler(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/chat/completions", nil))
	require.Equal(t, []string{"/health", "/api/inflight/123/cancel", "/v1/chat/completions"}, seen)
}

// Run the actual listener, scheduler and reload path. Only the worker and
// GPU memory readings are simulated. The replacement drops both old models.
func TestReload_ActiveQueuedAndArrivingRequests(t *testing.T) {
	if os.Getenv("FANCYLM_TEST_RELOAD_CHILD") == "1" {
		os.Args = []string{os.Args[0], "-config", "config.yaml", "-watch-config", "-listen", os.Getenv("FANCYLM_TEST_LISTEN")}
		main()
		return
	}
	if os.PathSeparator == '\\' {
		t.Skip("subprocess test requires POSIX and SIGHUP")
	}
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0700))
	}
	address := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer l.Close()
		return l.Addr().String()
	}
	listen := address()
	url := "http://" + listen
	const worker = `#!/usr/bin/env python3
import http.server, pathlib, sys, time
class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{}')
    def do_POST(self):
        self.rfile.read(int(self.headers.get('Content-Length', 0)))
        self.send_response(200)
        self.send_header("Content-Type","text/event-stream")
        self.end_headers()
        self.wfile.write(b'data: {"choices":[{"delta":{"content":"begin"}}]}\n\n')
        self.wfile.flush()
        if pathlib.Path(sys.argv[0]).name == 'active':
            while not pathlib.Path("release").exists(): time.sleep(.01)
        self.wfile.write(b'data: {"choices":[{"delta":{"content":"end"}}]}\n\ndata: [DONE]\n\n')
http.server.HTTPServer(("127.0.0.1",int(sys.argv[-1].split(":")[-1])),Handler).serve_forever()
`
	_, port, err := net.SplitHostPort(address())
	require.NoError(t, err)
	configure := func(names ...string) {
		cfg := "startPort: " + port + "\ngpuPlacement:\n  simulatedGPUs: [8192]\n  reserveMiB: 1024\nmodels:\n"
		for _, name := range names {
			write(name, worker)
			cfg += fmt.Sprintf("  %s:\n    placement: {engine: simulated, executable: %q, simulatedMiB: 6000}\n", name, filepath.Join(dir, name))
		}
		write("config.yaml", cfg)
	}
	configure("active", "queued")
	logPath := filepath.Join(dir, "router.log")
	log, err := os.Create(logPath)
	require.NoError(t, err)
	defer log.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestReload_ActiveQueuedAndArrivingRequests$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "FANCYLM_TEST_RELOAD_CHILD=1", "FANCYLM_TEST_LISTEN="+listen, "XDG_CONFIG_HOME="+dir)
	cmd.Stdout, cmd.Stderr = log, log
	require.NoError(t, cmd.Start())
	defer func() {
		cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Errorf("router shutdown: %v", err)
		}
		if t.Failed() {
			data, _ := os.ReadFile(logPath)
			t.Log(string(data))
		}
	}()
	client := &http.Client{Timeout: 15 * time.Second}
	waitFor := func(check func() bool) {
		t.Helper()
		require.Eventually(t, check, 10*time.Second, 20*time.Millisecond)
	}
	get := func(path string) string {
		resp, err := client.Get(url + path)
		if err != nil {
			return ""
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	waitFor(func() bool { return get("/health") == "OK" })
	chat := func(model string) <-chan string {
		ch := make(chan string, 1)
		go func() {
			resp, err := client.Post(url+"/v1/chat/completions", "application/json", strings.NewReader(fmt.Sprintf(`{"model":%q,"messages":[],"stream":true}`, model)))
			if err != nil {
				ch <- err.Error()
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			ch <- fmt.Sprintf("%d %v %s", resp.StatusCode, err, body)
		}()
		return ch
	}
	active := chat("active")
	waitFor(func() bool { return strings.Contains(get("/api/placement"), `"active":1`) })
	queued := chat("queued")
	waitFor(func() bool { return strings.Contains(get("/api/placement"), "Insufficient free VRAM") })
	// A rejected reload must leave both requests and the current router intact.
	write("config.yaml", "models: [")
	require.NoError(t, cmd.Process.Signal(syscall.SIGHUP))
	waitFor(func() bool {
		b, _ := os.ReadFile(logPath)
		return strings.Contains(string(b), "failed to reload config")
	})
	require.Contains(t, get("/api/placement"), "Insufficient free VRAM")
	configure("replacement")
	waitFor(func() bool {
		b, _ := os.ReadFile(logPath)
		return strings.Contains(string(b), "waiting for admitted requests")
	})
	arrival := chat("replacement")
	select {
	case result := <-arrival:
		t.Fatalf("request bypassed drain: %s", result)
	case <-time.After(150 * time.Millisecond):
	}
	require.Equal(t, "OK", get("/health"))
	write("release", "")
	for _, result := range []<-chan string{active, queued, arrival} {
		body := <-result
		require.Contains(t, body, "200 <nil>")
		require.Contains(t, body, "begin")
		require.Contains(t, body, "end")
		require.Contains(t, body, "[DONE]")
	}
}

func TestReload_IgnoredWebsocketReleasesPermit(t *testing.T) {
	gate := newReloadGate()
	req := httptest.NewRequest("GET", "/upstream/comfy/ws", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	gate.wrap(func(_ http.ResponseWriter, r *http.Request) {
		require.False(t, gate.permits.TryAcquire(math.MaxInt64))
		swaputil.ReleaseIgnoredWebsocket(r)
		require.True(t, gate.permits.TryAcquire(math.MaxInt64))
		gate.permits.Release(math.MaxInt64)
	})(httptest.NewRecorder(), req)
	require.True(t, gate.permits.TryAcquire(math.MaxInt64))
}
