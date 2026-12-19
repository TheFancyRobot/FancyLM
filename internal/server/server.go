package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/capcompat"
	"github.com/TheFancyRobot/FancyLM/internal/chain"
	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/docagent"
	"github.com/TheFancyRobot/FancyLM/internal/event"
	"github.com/TheFancyRobot/FancyLM/internal/hint"
	"github.com/TheFancyRobot/FancyLM/internal/hw"
	"github.com/TheFancyRobot/FancyLM/internal/logmon"
	"github.com/TheFancyRobot/FancyLM/internal/mcptools"
	"github.com/TheFancyRobot/FancyLM/internal/mcptools/sourcecode"
	"github.com/TheFancyRobot/FancyLM/internal/perf"
	"github.com/TheFancyRobot/FancyLM/internal/router"
	"github.com/TheFancyRobot/FancyLM/internal/store"
	"github.com/TheFancyRobot/FancyLM/internal/swaputil"
	"github.com/TheFancyRobot/FancyLM/internal/tailcat"
)

// Server owns the HTTP mux, cross-cutting middleware, and the local/peer model
// dispatch. It supersedes router.Server: it builds the local and peer routers
// directly and dispatches between them itself.
type Server struct {
	aliasMu        sync.Mutex
	aliases        atomic.Pointer[aliasRoutes]
	scanMu         sync.Mutex
	engineJob      setupJob
	catalogUse     sync.RWMutex
	EditLibrary    LibraryEditor
	ModelEditorKey string
	labels         map[string]string
	idleMu         sync.RWMutex
	idleOverrides  map[string]int
	cfg            config.Config

	logs *logmon.Group

	perf     perfSource
	inflight *inflightTracker
	metrics  *metricsMonitor
	store    store.Store
	build    BuildInfo
	hardware *hw.HardwareSnapshot

	// reference is FancyLM's own embedded documentation, served to the
	// Playground's agentic chat and to external MCP clients through /api/mcp.
	// It is immutable and independent of cfg, so the same library is shared
	// across the Server instances a hot config reload creates. A nil value
	// disables the endpoint; Docs methods are nil-receiver safe.
	reference *docagent.Docs

	// capcompat holds model capabilities discovered from upstream servers.
	// It is refreshed when a model becomes ready and read by /v1/models, so
	// an unloaded model still advertises what it can do. A nil value disables
	// discovery; Service methods are nil-receiver safe.
	capcompat *capcompat.Service

	// capcompatCancel unsubscribes the listener that stores what processes
	// detect about their upstream. The event dispatcher is process-wide, so a
	// hot config reload would otherwise leave the retired Server storing
	// alongside the new one.
	capcompatCancel context.CancelFunc

	// tools is the MCP tool surface served at /api/mcp. Providers are
	// aggregated here rather than enumerated in the handler, so a future
	// provider that proxies an upstream MCP endpoint plugs in without
	// touching the transport.
	tools *mcptools.Registry

	profileMu     sync.RWMutex
	activeProfile string

	// pause rejects requests for local models while inference is paused. It
	// is shared across the Server instances a hot config reload creates.
	pause *PauseState

	local router.LocalRouter
	peer  router.PeerRouter

	mux     *http.ServeMux
	handler http.Handler

	shutdownCtx    context.Context
	shutdownFn     context.CancelFunc
	shuttingDown   atomic.Bool
	tailcatAddress atomic.Pointer[string]
}

func (s *Server) SetTailcatAddress(address string) {
	value := address
	s.tailcatAddress.Store(&value)
}

func (s *Server) TailcatAddress() string {
	if value := s.tailcatAddress.Load(); value != nil {
		return *value
	}
	return ""
}

type tailcatRequestContextKey struct{}

func isTailcatRequest(ctx context.Context) bool {
	marked, _ := ctx.Value(tailcatRequestContextKey{}).(bool)
	return marked
}

// ActiveProfile returns the active runtime profile, or an empty string when no
// profile is active.
func (s *Server) ActiveProfile() string {
	s.profileMu.RLock()
	defer s.profileMu.RUnlock()
	return s.activeProfile
}

// setActiveProfile updates the runtime selection. An empty name deactivates
// profiles. It returns whether the selection changed.
func (s *Server) setActiveProfile(name string) (bool, error) {
	if name != "" {
		if _, ok := s.cfg.Profiles[name]; !ok {
			return false, fmt.Errorf("profile %q not found", name)
		}
	}
	s.profileMu.Lock()
	if s.activeProfile == name {
		s.profileMu.Unlock()
		return false, nil
	}
	s.activeProfile = name
	s.profileMu.Unlock()

	s.logs.ProxyLogs.Infof("active profile changed to %q", name)
	event.Emit(swaputil.ProfileChangedEvent{Active: name})
	return true, nil
}

// modelPostJSONRoutes are endpoints with a model id in the JSON request body.
var modelPostJSONRoutes = []string{
	"/v1/chat/completions",
	"/v1/responses",
	"/v1/completions",
	"/v1/messages",
	"/v1/messages/count_tokens",
	"/v1/embeddings",
	"/reranking",
	"/rerank",
	"/v1/rerank",
	"/v1/reranking",
	"/infill",
	"/completion",
	"/v1/audio/speech",
	"/v1/audio/voices",
	"/v1/images/generations",
	"/sdapi/v1/txt2img",
	"/sdapi/v1/img2img",
	"/v1/systemone",

	// audio.cpp generic task API
	"/audioapi/v1/tasks/run",

	// versionless routes, the /v/ is stripped before the request is forwarded upstream
	// see issue #728
	"/v/chat/completions",
	"/v/responses",
	"/v/completions",
	"/v/messages",
	"/v/messages/count_tokens",
	"/v/embeddings",
	"/v/rerank",
	"/v/reranking",
}

// modelPostFormRoutes are multipart/form-data endpoints with a model id in the form data
var modelPostFormRoutes = []string{
	"/v1/audio/transcriptions",
	"/v1/images/edits",
}

// modelGetRoutes are model-dispatched GET endpoints (the model arrives as a
// query parameter).
var modelGetRoutes = []string{
	"/v1/audio/voices",
	"/sdapi/v1/loras",
	"/props",

	// websocket upgrade, OpenAI Realtime API style (?model=..., or the
	// model named by the first session.update event)
	"/v1/realtime",
}

// meteredRoutes maps every endpoint the metrics middleware records to the
// kind of inference it performs. A path is metered if and only if it is
// listed here, so the table is both the gate and the task label. Listing-only
// endpoints such as /v1/audio/voices, /props and /sdapi/v1/loras are left out.
var meteredRoutes = map[string]hint.Task{
	"/v1/chat/completions": hint.TaskChat,
	"/v1/responses":        hint.TaskChat,
	"/v1/completions":      hint.TaskChat,
	"/v1/messages":         hint.TaskChat,
	"/completion":          hint.TaskChat,
	"/infill":              hint.TaskChat,

	"/v1/embeddings": hint.TaskEmbedding,

	"/rerank":       hint.TaskRerank,
	"/reranking":    hint.TaskRerank,
	"/v1/rerank":    hint.TaskRerank,
	"/v1/reranking": hint.TaskRerank,

	"/v1/messages/count_tokens": hint.TaskTokenCount,

	"/v1/images/generations": hint.TaskImageGeneration,
	"/sdapi/v1/txt2img":      hint.TaskImageGeneration,
	"/v1/images/edits":       hint.TaskImageEdit,
	"/sdapi/v1/img2img":      hint.TaskImageEdit,

	"/v1/audio/speech":         hint.TaskSpeech,
	"/v1/audio/transcriptions": hint.TaskTranscription,

	"/v1/systemone":          hint.TaskDecision,
	"/audioapi/v1/tasks/run": hint.TaskAudio,

	// a websocket, recorded once per session when it closes
	"/v1/realtime": hint.TaskRealtime,

	// versionless routes, see issue #728
	"/v/chat/completions":      hint.TaskChat,
	"/v/responses":             hint.TaskChat,
	"/v/completions":           hint.TaskChat,
	"/v/messages":              hint.TaskChat,
	"/v/messages/count_tokens": hint.TaskTokenCount,
	"/v/embeddings":            hint.TaskEmbedding,
	"/v/rerank":                hint.TaskRerank,
	"/v/reranking":             hint.TaskRerank,
}

// meteredTask reports the task for a metered endpoint path, and whether the
// path is metered at all.
func meteredTask(path string) (hint.Task, bool) {
	task, ok := meteredRoutes[path]
	return task, ok
}

// BuildInfo carries version metadata surfaced by GET /api/version.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

// New constructs the selected local router, peer router, and HTTP handlers
// using the supplied configuration and shared services.
//
// code serves FancyLM's own source over MCP. It is built once by the caller
// and shared across reloads, so its checkout is fetched once per process; nil
// leaves the code__* tools out.
//
// pause is shared across reloads too, so a reload keeps inference paused; nil
// starts a fresh, unpaused state.
func New(cfg config.Config, logs *logmon.Group, perfCtl *perf.Controller, st store.Store, build BuildInfo, hardware *hw.HardwareSnapshot, refs *docagent.Docs, code *sourcecode.Provider, pause *PauseState) (*Server, error) {
	s, err := Prepare(cfg, logs, st, build, hardware, refs, code, pause)
	if err != nil {
		return nil, err
	}
	s.Start(perfCtl)
	return s, nil
}

// Prepare validates and builds a replacement without starting model workers.
// Call Start after the previous server has released its ports and GPUs.
func Prepare(cfg config.Config, logs *logmon.Group, st store.Store, build BuildInfo, hardware *hw.HardwareSnapshot, refs *docagent.Docs, code *sourcecode.Provider, pause *PauseState) (*Server, error) {
	if st == nil {
		return nil, fmt.Errorf("store is required")
	}

	edits, err := st.ModelAliasEdits(context.Background())
	if err != nil {
		return nil, fmt.Errorf("loading model aliases: %w", err)
	}
	var local router.LocalRouter

	switch cfg.Routing.Router.Use {
	case "capacity", "gpu":
		local, err = router.NewCapacity(cfg, logs)
		if err != nil {
			return nil, fmt.Errorf("creating capacity router: %w", err)
		}
	case "matrix":
		local, err = router.NewMatrix(cfg, logs)
		if err != nil {
			return nil, fmt.Errorf("creating matrix router: %w", err)
		}
	default: // "group"
		local, err = router.NewGroup(cfg, logs)
		if err != nil {
			return nil, fmt.Errorf("creating group router: %w", err)
		}
	}

	peer, err := router.NewPeer(cfg, logs.ProxyLogs)
	if err != nil {
		return nil, fmt.Errorf("creating peer router: %w", err)
	}

	if pause == nil {
		pause = NewPauseState()
	}
	local.SetStartGate(pause.startGate)
	overrides, err := st.IdleTimeouts(context.Background())
	if err != nil {
		local.Shutdown(time.Second)
		return nil, fmt.Errorf("loading idle timeouts: %w", err)
	}
	labels, err := st.ModelLabels(context.Background())
	if err != nil {
		local.Shutdown(time.Second)
		return nil, fmt.Errorf("loading model labels: %w", err)
	}
	splits, err := st.PolyStrataOverrides(context.Background())
	if err != nil {
		local.Shutdown(time.Second)
		return nil, fmt.Errorf("loading PolyStrata settings: %w", err)
	}
	for id, split := range splits {
		if engine := cfg.SplitEngine(id); engine != "" && split.Validate(cfg.GPUPlacement, engine, cfg.Models[id].Placement.Parallel) == nil {
			local.SetPolyStrataOverride(id, &split)
		}
	}
	engines, err := st.ModelEngines(context.Background())
	if err != nil {
		local.Shutdown(time.Second)
		return nil, fmt.Errorf("loading model engines: %w", err)
	}
	for id, name := range engines {
		// A catalog edit can remove a runtime or change a model's format.
		if cfg.AllowsEngine(id, name) {
			local.SetEngineOverride(id, name)
		}
	}
	metrics := newMetricsMonitor(logs.ProxyLogs, cfg.MetricsMaxInMemory, cfg.CaptureBuffer, st)
	if err := metrics.prices.load(cfg, st); err != nil {
		metrics.Close()
		local.Shutdown(time.Second)
		return nil, fmt.Errorf("loading model prices: %w", err)
	}
	shutdownCtx, shutdownFn := context.WithCancel(context.Background())
	s := &Server{
		cfg:           cfg,
		idleOverrides: overrides,
		labels:        labels,
		logs:          logs,
		inflight:      newInflightTracker(),
		metrics:       metrics,
		store:         st,
		build:         build,
		hardware:      hardware,
		reference:     refs,
		activeProfile: cfg.Hooks.OnStartup.Profile,
		pause:         pause,
		local:         local,
		peer:          peer,
		shutdownCtx:   shutdownCtx,
		shutdownFn:    shutdownFn,
	}
	for id := range cfg.Models {
		s.refreshIdleTimeout(id)
	}
	s.capcompat = capcompat.New(st.Cache(), logs.ProxyLogs)
	peer.StartCatalog(st.Cache(), func(peerID string) {
		event.Emit(swaputil.PeerCatalogChangedEvent{PeerID: peerID})
	})
	s.capcompatCancel = event.On(s.onUpstreamDetected)

	providers := []mcptools.Provider{
		docagent.NewDocsProvider(refs),
		mcptools.NewSysProvider(nil),
		config.NewConfigProvider(cfg),
	}
	if code != nil {
		providers = append(providers, code)
	}
	tools, err := mcptools.New(providers...)
	if err != nil {
		return nil, fmt.Errorf("building the MCP tool registry: %w", err)
	}
	s.tools = tools

	s.routes()
	s.restoreAliases(edits)
	return s, nil
}

// Start enables background work once, before accepting requests.
func (s *Server) Start(perfCtl *perf.Controller) {
	// a nil *perf.Controller must stay a nil interface
	if perfCtl != nil {
		s.perf = perfCtl
	}
	s.local.SetPerformance(perfCtl)
	s.startPriceSync()
	s.startPreload()
}

// localPeerHandler dispatches a model-routed request to the local or peer
// router. The model is resolved once via swaputil.FetchContext.
func (s *Server) localPeerHandler(w http.ResponseWriter, r *http.Request) {
	stripVersionPrefix(r)
	stripAudioAPIPrefix(r)

	data, err := swaputil.FetchContext(r, s.cfg)
	if err != nil {
		swaputil.SendError(w, r, swaputil.ErrNoModelInContext)
		return
	}

	if s.serveConfiguredVoices(w, r, data.ModelID) {
		return
	}

	switch {
	case s.local.Handles(data.ModelID):
		s.logs.ProxyLogs.Debugf("dispatch: using local process for model: %s", data.ModelID)
		s.serveLocal(w, r)
	case s.peer.Handles(data.ModelID):
		s.logs.ProxyLogs.Debugf("dispatch: using peer for model: %s", data.ModelID)
		s.peer.ServeHTTP(w, r)
	default:
		swaputil.SendError(w, r, router.ErrNoRouterFound)
	}
}

// serveConfiguredVoices answers GET /v1/audio/voices from the model's
// capabilities.voices when it is set, without starting the model or contacting
// the upstream. It reports whether it wrote the response.
func (s *Server) serveConfiguredVoices(w http.ResponseWriter, r *http.Request, modelID string) bool {
	if r.Method != http.MethodGet || r.URL.Path != "/v1/audio/voices" {
		return false
	}
	mc, ok := s.cfg.Models[modelID]
	if !ok || len(mc.Capabilities.Voices) == 0 {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"voices": mc.Capabilities.Voices,
		"model":  modelID,
	})
	return true
}

// stripVersionPrefix rewrites versionless /v/... requests to their /... form
// before forwarding upstream (issue #728).
func stripVersionPrefix(r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/v/") {
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/v")
	}
}

// stripAudioAPIPrefix rewrites /audioapi/... requests to their /... form
// before forwarding upstream, so /audioapi/v1/tasks/run reaches the upstream
// as /v1/tasks/run.
func stripAudioAPIPrefix(r *http.Request) {
	r.URL.Path = strings.TrimPrefix(r.URL.Path, "/audioapi")
}

// routes builds the mux, registers every route, and wraps the mux with the
// global CORS middleware.
func (s *Server) routes() {
	s.publishAliases(s.cfg)
	authMW := CreateAuthMiddleware(s.cfg)
	modelMWs := []chain.Middleware{authMW, createContentTypeMiddleware(s.cfg.MaxRequestBodyBytes())}
	// globalConcurrencyLimit guards the top of the inference chain; a limit of
	// 0 (the default) means no limit, so the handler is left out of the chain
	// entirely rather than wrapping every request in a no-op semaphore.
	if s.cfg.GlobalConcurrencyLimit > 0 {
		modelMWs = append(modelMWs, CreateConcurrencyLimitMiddleware(s.cfg.GlobalConcurrencyLimit))
	}
	// The selector middleware resolves the current aliases once. The rest
	// of the chain must never reapply a deleted or reassigned YAML alias.
	base := s.cfg
	base.ModelAliases = nil
	modelMWs = append(modelMWs,
		CreateProfileMiddleware(s),
		CreateSelectorMiddleware(s),
		CreateRequestContextMiddleware(base),
		CreateInflightMiddleware(s.inflight, base),
		CreateFilterMiddleware(base, s.store),
		CreateFormFilterMiddleware(base),
		CreateMetricsMiddleware(s.metrics, base),
	)
	modelChain := chain.New(modelMWs...)
	// Custom endpoints only need auth.
	apiChain := chain.New(authMW)

	mux := http.NewServeMux()
	dispatch := http.HandlerFunc(s.localPeerHandler)

	for _, path := range modelPostJSONRoutes {
		mux.Handle("POST "+path, modelChain.Then(dispatch))
	}
	for _, path := range modelPostFormRoutes {
		mux.Handle("POST "+path, modelChain.Then(dispatch))
	}
	for _, path := range modelGetRoutes {
		h := modelChain.Then(dispatch)
		switch path {
		case "/v1/realtime":
			// Realtime transcription clients name the model in a
			// session.update event rather than the URL; see realtime_defer.go.
			h = deferRealtimeModel(authMW, h)
		case "/props":
			// autoload=false must not start the model; see props.go.
			h = modelChain.ThenFunc(s.handleProps)
		}
		mux.Handle("GET "+path, h)
	}

	// FancyLM API + custom endpoints.
	mux.Handle("GET /v1/models", apiChain.ThenFunc(s.handleListModels))
	mux.Handle("GET /models", apiChain.ThenFunc(s.handleListModels))
	mux.Handle("GET /logs", apiChain.ThenFunc(s.handleLogs))
	mux.Handle("GET /logs/stream", apiChain.ThenFunc(s.handleLogStream))
	mux.Handle("GET /logs/stream/{logMonitorID...}", apiChain.ThenFunc(s.handleLogStream))

	mux.HandleFunc("GET /health", handleHealth)
	mux.HandleFunc("GET /wol-health", handleHealth)
	mux.HandleFunc("GET /{$}", handleRootRedirect)

	// Embedded UI. ServeMux's built-in /ui -> /ui/ redirect uses an absolute
	// Location, which would drop a prefix-stripping reverse proxy's path
	// prefix; this exact-match route keeps it relative instead (308 preserves
	// the method).
	mux.HandleFunc("/ui", func(w http.ResponseWriter, r *http.Request) {
		redirectRelative(w, "ui/", http.StatusPermanentRedirect)
	})
	mux.Handle("GET /ui/", chain.New(authMW).ThenFunc(s.handleUI))
	// The browser fetches the web app manifest - and the icons it references -
	// itself while deciding whether to offer installing the PWA, and it has no
	// way to attach an API key to those requests. Serve them without auth so
	// the install prompt isn't silently lost behind a 401 when apiKeys is set
	// (issue #1175).
	for _, name := range []string{
		"site.webmanifest",
		"web-app-manifest-192x192.png",
		"web-app-manifest-512x512.png",
	} {
		mux.HandleFunc("GET /ui/"+name, s.handleUI)
	}
	mux.HandleFunc("GET /favicon.ico", s.handleFavicon)

	// Prometheus metrics (wrapped by apiChain, matches the legacy endpoint).
	mux.Handle("GET /metrics", apiChain.ThenFunc(s.handleMetrics))

	// Operations endpoints.
	mux.Handle("GET /unload", apiChain.ThenFunc(s.handleUnload))
	mux.Handle("GET /running", apiChain.ThenFunc(s.handleRunning))

	mux.HandleFunc("GET /upstream", handleUpstreamRedirect)
	mux.Handle("/upstream/{upstreamPath...}", apiChain.ThenFunc(func(w http.ResponseWriter, r *http.Request) {
		s.aliases.Load().upstream.ServeHTTP(w, r)
	}))

	// ComfyUI compatibility passthrough. This uses the fixed comfyui_auto model,
	// whose compatibility settings are applied while loading config. A GET to
	// /ws may not start an unloaded model.
	mux.Handle("/comfyui", apiChain.ThenFunc(handleComfyUIRedirect))
	mux.Handle("/comfyui/{comfyPath...}", apiChain.ThenFunc(s.handleComfyUI))

	// audio.cpp UI passthrough. This uses the fixed audiocpp_auto model so
	// requests do not have to name a model.
	mux.Handle("/audiocpp", apiChain.ThenFunc(handleAudioCppRedirect))
	mux.Handle("/audiocpp/{audioCppPath...}", apiChain.ThenFunc(s.handleAudioCpp))

	// API group (API-key protected) consumed by the UI.
	mux.Handle("GET /api/placement/events", apiChain.ThenFunc(s.handlePlacementEvents))
	mux.Handle("GET /api/pricing/market", apiChain.ThenFunc(s.usingCatalog(s.handlePriceList)))
	mux.Handle("GET /api/pricing/litellm", apiChain.ThenFunc(s.usingCatalog(s.handlePriceList)))
	mux.Handle("GET /api/models/configuration/{model...}", apiChain.ThenFunc(s.handleModelConfiguration))
	mux.Handle("PUT /api/models/configuration/{model...}", apiChain.ThenFunc(s.handleModelConfiguration))
	mux.Handle("GET /api/placement", apiChain.ThenFunc(s.handlePlacement))
	mux.Handle("GET /api/engines", apiChain.ThenFunc(s.handleEngines))
	mux.Handle("POST /api/engines", apiChain.ThenFunc(s.handleEngines))
	mux.Handle("GET /api/polystrata", apiChain.ThenFunc(s.handlePolyStrata))
	mux.Handle("POST /api/polystrata", apiChain.ThenFunc(s.handlePolyStrata))
	mux.Handle("GET /api/aliases", apiChain.ThenFunc(s.handleAliases))
	mux.Handle("PUT /api/aliases", apiChain.ThenFunc(s.usingCatalog(s.handleEditAlias)))
	mux.Handle("GET /api/model-library", apiChain.ThenFunc(s.handleLibrary))
	mux.Handle("PUT /api/model-library", apiChain.ThenFunc(s.handleSaveLibrary))
	mux.Handle("GET /api/settings/idle-timeout", apiChain.ThenFunc(s.handleGlobalIdleTimeout))
	mux.Handle("PUT /api/settings/idle-timeout", apiChain.ThenFunc(s.usingCatalog(s.handleGlobalIdleTimeout)))
	mux.Handle("GET /api/settings/thinking-tags", apiChain.ThenFunc(s.handleReadSettings))
	mux.Handle("PUT /api/settings/thinking-tags", apiChain.ThenFunc(s.usingCatalog(s.handleSaveGlobalThinkingTagSettings)))
	mux.Handle("GET /api/models/settings/{model...}", apiChain.ThenFunc(s.handleReadSettings))
	mux.Handle("PUT /api/models/settings/{model...}", apiChain.ThenFunc(s.usingCatalog(s.handleModelSettings)))
	mux.Handle("PUT /api/models/idle-timeout/{model...}", apiChain.ThenFunc(s.usingCatalog(s.handleIdleTimeout)))
	mux.Handle("POST /api/models/unload", apiChain.ThenFunc(s.handleAPIUnloadAll))
	mux.Handle("POST /api/models/unload/{model...}", apiChain.ThenFunc(s.handleAPIUnloadModel))
	mux.Handle("POST /api/models/pause", apiChain.ThenFunc(s.handleAPIPause))
	mux.Handle("POST /api/models/resume", apiChain.ThenFunc(s.handleAPIResume))
	mux.Handle("GET /api/profiles", apiChain.ThenFunc(s.handleAPIProfiles))
	mux.Handle("PUT /api/profiles/active", apiChain.ThenFunc(s.usingCatalog(s.handleAPIActiveProfile)))
	mux.Handle("POST /api/inflight/{id}/cancel", apiChain.ThenFunc(s.handleAPICancelInflight))
	mux.Handle("GET /api/events", apiChain.ThenFunc(s.handleAPIEvents))
	mux.Handle("GET /api/events/logs", apiChain.ThenFunc(s.handleAPILogEvents))
	mux.Handle("GET /api/metrics/activity", apiChain.ThenFunc(s.handleAPIActivity))
	mux.Handle("GET /api/metrics/stats", apiChain.ThenFunc(s.handleAPIActivityStats))
	mux.Handle("GET /api/performance", apiChain.ThenFunc(s.handleAPIPerformance))
	mux.Handle("GET /api/version", apiChain.ThenFunc(s.handleAPIVersion))
	mux.Handle("GET /api/hardware", apiChain.ThenFunc(s.handleAPIHardware))
	mux.Handle("GET /api/tailcat", apiChain.ThenFunc(s.handleAPITailcat))
	mux.Handle("GET /api/peers", apiChain.ThenFunc(s.handleAPIPeers))
	mux.Handle("POST /api/peers/{peer}/refresh", apiChain.ThenFunc(s.handleAPIRefreshPeer))
	mux.Handle("GET /api/captures/{id}", apiChain.ThenFunc(s.handleAPICapture))

	// Stateless MCP server exposing FancyLM's own documentation as tools,
	// consumed by the Playground's agentic chat and by any external MCP client.
	// Registered without a method so non-POST reaches the handler and gets a
	// 405 with Allow, rather than the mux's bare 404.
	if !s.cfg.HelpAgent.Disable {
		mux.Handle("/api/mcp", apiChain.ThenFunc(s.handleAPIMCP))
	}

	s.mux = mux
	s.handler = chain.New(CreateRequestLogMiddleware(s.logs.HttpLogs), CreateCORSMiddleware(s.cfg)).Then(mux)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// ServeTailcatHTTP applies Tailcat's deliberately narrow HTTP capability
// surface before delegating to the normal, API-key-protected handler.
func (s *Server) ServeTailcatHTTP(w http.ResponseWriter, r *http.Request) {
	tc := s.cfg.Tailcat
	if !s.cfg.TailcatEnabled() || tc == nil {
		http.NotFound(w, r)
		return
	}
	// tailcat.allow is enforced per request rather than by the Tailcat
	// listener so config reloads can change it without restarting the
	// listener, and so removed keys lose access on kept-alive connections.
	if !tailcatClientAllowed(tc.Allow, r) {
		http.Error(w, "Tailcat client not allowed", http.StatusForbidden)
		return
	}

	inference := isTailcatInferenceRequest(r)
	if !tc.Admin {
		allowed := r.Method == http.MethodGet && (r.URL.Path == "/health" || r.URL.Path == "/v1/models" || r.URL.Path == "/models")
		if r.Method == http.MethodOptions {
			allowed = isTailcatInferencePath(r.URL.Path)
		}
		if inference {
			allowed = true
		}
		if !allowed {
			http.NotFound(w, r)
			return
		}
	}

	if inference && r.Method != http.MethodOptions {
		// Normalize first so the model lookup sees the same body format the
		// model chain will. A body over the size cap gets a 413 so the client
		// knows to send less; other body errors look like an unknown model.
		if bodyErr := prepareModelBody(w, r, s.cfg.MaxRequestBodyBytes()); bodyErr != nil {
			if bodyErr.status == http.StatusRequestEntityTooLarge {
				swaputil.SendResponse(w, r, bodyErr.status, bodyErr.message)
				return
			}
			http.NotFound(w, r)
			return
		}
		model, err := swaputil.ExtractModel(r)
		if bodyErr := bodyTooLargeFrom(err); bodyErr != nil {
			swaputil.SendResponse(w, r, bodyErr.status, bodyErr.message)
			return
		}
		if err != nil || !tailcatModelAllowed(tc.Models, model) {
			http.NotFound(w, r)
			return
		}
	}
	r = r.WithContext(context.WithValue(r.Context(), tailcatRequestContextKey{}, true))
	s.handler.ServeHTTP(w, r)
}

// tailcatClientAllowed reports whether the request's authenticated Tailcat
// node key is in allow. Access is denied by default: an empty allow list
// permits no client, and "*" permits every client.
func tailcatClientAllowed(allow []string, r *http.Request) bool {
	if slices.Contains(allow, config.TailcatAllowAll) {
		return true
	}
	nodeKey, ok := tailcat.NodeKeyFromContext(r.Context())
	return ok && slices.Contains(allow, nodeKey)
}

func isTailcatInferenceRequest(r *http.Request) bool {
	if r.Method == http.MethodPost {
		for _, path := range modelPostJSONRoutes {
			if r.URL.Path == path {
				return true
			}
		}
		for _, path := range modelPostFormRoutes {
			if r.URL.Path == path {
				return true
			}
		}
	}
	if r.Method == http.MethodGet {
		for _, path := range modelGetRoutes {
			if r.URL.Path == path {
				return true
			}
		}
	}
	return false
}

func isTailcatInferencePath(path string) bool {
	for _, candidate := range modelPostJSONRoutes {
		if path == candidate {
			return true
		}
	}
	for _, candidate := range modelPostFormRoutes {
		if path == candidate {
			return true
		}
	}
	for _, candidate := range modelGetRoutes {
		if path == candidate {
			return true
		}
	}
	return false
}

func tailcatModelAllowed(models []string, id string) bool {
	for _, exposed := range models {
		if exposed == "*" || exposed == id {
			return true
		}
	}
	return false
}

// CloseStreams cancels long-lived response streams (Server-Sent Events) so a
// graceful httpServer.Shutdown can drain without blocking on them. It does not
// tear down routers; call Shutdown for that. Safe to call repeatedly.
func (s *Server) CloseStreams() {
	s.shutdownFn()
}

// Shutdown stops the local and peer routers in parallel. It is idempotent;
// repeated calls return nil without re-running shutdown.
//
// Callers must drain inflight HTTP requests (httpServer.Shutdown) before
// calling this, otherwise inflight requests 502 when their processes are torn
// down. Call CloseStreams before httpServer.Shutdown so SSE streams do not
// block the drain.
func (s *Server) Shutdown(timeout time.Duration) error {
	if !s.shuttingDown.CompareAndSwap(false, true) {
		return nil
	}
	s.engineJob.status(true)
	s.shutdownFn()
	if s.capcompatCancel != nil {
		s.capcompatCancel()
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error

	// Server.Shutdown is a closed list: anything holding resources that is not
	// released here leaks. The tool registry is cheap today and expensive once
	// a provider holds upstream connections or subprocesses.
	if err := s.tools.Shutdown(timeout); err != nil {
		errs = append(errs, err)
	}

	for _, rt := range []router.Router{s.local, s.peer} {
		if rt == nil {
			continue
		}
		wg.Add(1)
		go func(rt router.Router) {
			defer wg.Done()
			if err := rt.Shutdown(timeout); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}(rt)
	}

	wg.Wait()

	// Stop the capture prune goroutine before the caller closes the store.
	// A request still finishing can store a capture after this; its prune
	// request is dropped and the next server's pruner catches up.
	if s.metrics != nil {
		s.metrics.prices.worker.Wait()
		if err := s.metrics.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
