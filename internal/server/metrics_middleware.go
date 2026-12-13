package server

import (
	"bytes"
	"io"
	"net/http"
	"strings"

	"github.com/TheFancyRobot/FancyLM/internal/chain"
	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/hint"
	"github.com/TheFancyRobot/FancyLM/internal/swaputil"
)

// CreateMetricsMiddleware returns middleware that records token metrics for
// model-dispatched POST requests. It resolves the model, tees the response into
// a buffer, and parses token usage once the upstream handler returns.
//
// /v1/realtime websocket upgrades are recorded too, once per session when the
// socket closes; see realtime.go.
func CreateMetricsMiddleware(mm *metricsMonitor, cfg config.Config) chain.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			websocket := r.Method == http.MethodGet && swaputil.IsWebSocketUpgrade(r)
			if mm == nil || (r.Method != http.MethodPost && !websocket) {
				next.ServeHTTP(w, r)
				return
			}

			// Determine the model-routed endpoint path. Regular routes are
			// already meterable; /upstream/<model>/<path> is metered only when
			// the remaining path matches a model-dispatched endpoint.
			checkPath := r.URL.Path
			if strings.HasPrefix(r.URL.Path, "/upstream/") {
				var found bool
				_, _, checkPath, found = swaputil.FindModelInPath(cfg, strings.TrimPrefix(r.URL.Path, "/upstream"))
				if !found {
					next.ServeHTTP(w, r)
					return
				}
			}

			task, metered := meteredTask(checkPath)
			if !metered || websocket != (task == hint.TaskRealtime) {
				next.ServeHTTP(w, r)
				return
			}

			// Resolve the model now so downstream dispatch hits the context
			// fast path; FetchContext restores the request body for regular
			// routes and extracts the model from the URL for /upstream routes.
			data, err := swaputil.FetchContext(r, cfg)
			if err != nil {
				swaputil.SendError(w, r, swaputil.ErrNoModelInContext)
				return
			}

			// Keep the client's spelling in Model for request rewriting, but use
			// one routing and accounting identity for both names of a peer model.
			if _, local := cfg.Models[data.ModelID]; !local {
				if peer, model, ok := cfg.ResolvePeerModel(data.ModelID); ok {
					data.ModelID = config.PeerModelFQN(peer, model)
					r = r.WithContext(swaputil.SetContext(r.Context(), data))
				}
			}

			// Buffer the request body/headers for capture before dispatch
			// consumes them.
			cf := captureFieldsFor(checkPath)
			var reqBody []byte
			var reqHeaders map[string]string
			if mm.enableCaptures {
				if cf&captureReqBody != 0 && r.Body != nil {
					if buffered, err := io.ReadAll(r.Body); err == nil {
						reqBody = buffered
						r.Body.Close()
						r.Body = io.NopCloser(bytes.NewReader(reqBody))
					}
				}
				if cf&captureReqHeaders != 0 {
					reqHeaders = headerMap(r.Header)
					redactHeaders(reqHeaders)
				}
			}

			// Restrict Accept-Encoding to encodings we can decompress so the
			// buffered response body stays parseable.
			if ae := r.Header.Get("Accept-Encoding"); ae != "" {
				r.Header.Set("Accept-Encoding", filterAcceptEncoding(ae))
			}

			// The router or peer proxy fills the hint in while dispatching:
			// where the request went and what kind of server answered it.
			ctx, route := hint.New(r.Context())
			r = r.WithContext(ctx)

			recorder := newBodyCopier(w)
			if websocket {
				recorder.realtime = newRealtimeSession()
			}
			price := mm.prices.resolve(cfg, data.ModelID, mm.prices.selection(data.ModelID))
			if price.Rates != nil && (task == hint.TaskChat || task == hint.TaskEmbedding || task == hint.TaskRerank) {
				r.Header.Set("Accept-Encoding", "identity")
				pw := &priceWriter{responseBodyCopier: recorder, rates: *price.Rates, hint: route, path: checkPath, inputOnly: task != hint.TaskChat}
				if err := includeStreamUsage(r, checkPath); err != nil {
					http.Error(recorder, "could not read request body", http.StatusBadRequest)
				} else {
					next.ServeHTTP(pw, r)
					pw.finish()
				}
			} else {
				// For a websocket this returns when the session ends.
				next.ServeHTTP(recorder, r)
			}
			// A request abandoned before any response was written must not be
			// filed as a successful (empty-body) metric. See #1029.
			swaputil.MarkClientClosed(recorder, r)
			if websocket && recorder.Status() == http.StatusSwitchingProtocols {
				mm.recordRealtime(data.ModelID, task, r, recorder)
				return
			}
			// A refused upgrade (model failed to start, upstream error) is an
			// ordinary failed request.
			mm.record(data.ModelID, task, r, recorder, cf, reqBody, reqHeaders)
		})
	}
}
