// Package placement converts physical GPU readings into engine launch plans.
package placement

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/perf"
)

//go:embed adapter.py
var adapter string

//go:embed openvino.py
var openvinoWorker string

type Card struct {
	Reserved int       `json:"-"`
	HeldBy   string    `json:"heldBy,omitempty"`
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Index    int       `json:"index"`
	Total    int       `json:"totalMiB"`
	Free     int       `json:"freeMiB"`
	Stale    bool      `json:"stale"`
	Sampled  time.Time `json:"sampledAt"`
}

func Inventory(metrics []perf.Metric, freshness time.Duration) []Card {
	type memory struct {
		Card
		used, free              int64
		usedAt, freeAt, totalAt time.Time
	}
	cards := map[string]*memory{}
	for _, m := range metrics {
		d := m.Device()
		if m.Source() == config.MonitorTestdataSmi || d.Kind != perf.DeviceGPU {
			continue
		}
		switch m.Name() {
		case perf.MetricGPUMemUsed, perf.MetricGPUMemFree, perf.MetricGPUMemTotal:
		default:
			continue
		}
		c := cards[d.ID]
		if c == nil {
			c = &memory{Card: Card{ID: d.ID, Name: d.Name, Index: d.Index}}
			cards[d.ID] = c
		}
		switch m.Name() {
		case perf.MetricGPUMemUsed:
			c.used = int64(m.Value())
			c.usedAt = perf.CaptureTime(m)
		case perf.MetricGPUMemFree:
			c.free = int64(m.Value())
			c.freeAt = perf.CaptureTime(m)
		case perf.MetricGPUMemTotal:
			c.Total = int(m.Value() / (1 << 20))
			c.totalAt = perf.CaptureTime(m)
		}
	}
	out := make([]Card, 0, len(cards))
	for _, c := range cards {
		c.Sampled = c.usedAt
		free := int64(c.Total)<<20 - c.used
		invalid := c.used < 0
		if !c.freeAt.IsZero() {
			// Reported free memory already accounts for driver reservations.
			c.Sampled = c.freeAt
			free = c.free
			// Monitors merge each metric independently. Wait for a free reading
			// at least as recent as any competing usage report.
			invalid = free < 0 || c.usedAt.After(c.freeAt)
		}
		c.Free = max(0, min(c.Total, int(free>>20)))
		c.Stale = c.Total <= 0 || invalid || time.Since(c.totalAt) > freshness || time.Since(c.Sampled) > freshness
		out = append(out, c.Card)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

type Resident struct {
	Model   string         `json:"model"`
	Needs   map[string]int `json:"needs"`
	LastUse time.Time      `json:"-"`
}
type HybridPlan struct {
	CPULayers int  `json:"cpuLayers"`
	HostMiB   int  `json:"hostMiB"`
	CacheMiB  int  `json:"cacheMiB"`
	MoE       bool `json:"moe"`
}

type Launch struct {
	ExternalMiB     map[string]int `json:"-"`
	MemoryMiB       int            `json:"memoryMiB,omitempty"`
	Hybrid          *HybridPlan    `json:"hybrid,omitempty"`
	Engine          string         `json:"-"`
	engineEnv       []string
	plannedEnv      bool
	docker          *dockerRuntime
	cudaStartupVRAM atomic.Pointer[map[string]int]
	Argv            []string          `json:"argv"`
	Env             map[string]string `json:"env"`
	Needs           map[string]int    `json:"needs"`
	MinFreeMiB      map[string]int    `json:"minFreeMiB,omitempty"`
	Evict           []string          `json:"evict"`
	CUDACards       []string          `json:"cudaCards"`
}

// WorkerCommand applies the plan in the same environment that produced it.
func (l *Launch) WorkerCommand(ctx context.Context, modelEnv []string) (cmd *exec.Cmd, cleanup func(), container string, err error) {
	if l.plannedEnv {
		modelEnv = nil
	}
	env := slices.Concat(l.engineEnv, modelEnv)
	for key, value := range l.Env {
		env = append(env, key+"="+value)
	}
	if l.docker != nil {
		return l.docker.command(ctx, "worker", l.Argv, env, nil, l.MemoryMiB)
	}
	cmd = exec.CommandContext(ctx, l.Argv[0], l.Argv[1:]...)
	cmd.Env = append(cmd.Environ(), env...)
	return cmd, func() {}, "", nil
}

// Planner belongs to one model's cold start. Keep the busy and idle
// outcomes separately so a slow probe cannot miss every idle interval.
type Planner struct {
	Override string
	Engines  map[string]config.NamedEngine
	planners map[string]*enginePlanner
}

// Probe results and pinned container identities are specific to one runtime.
type enginePlanner struct {
	worker         *dockerRuntime
	engines        map[string]config.NamedEngine
	lastMiss       []byte
	lastMissSample time.Time
	evictionInput  []byte
	evictionPlan   *Launch
	docker         *dockerRuntime
}

func (p *enginePlanner) propose(ctx context.Context, cfg config.GPUPlacement, id string, m config.ModelConfig, cards []Card, idle []Resident) (*Launch, error) {
	u, err := url.Parse(m.Proxy)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return nil, fmt.Errorf("invalid worker port: %w", err)
	}
	if m.UseModelName != "" {
		id = m.UseModelName
	}
	// A change in host memory can unblock a hybrid plan without a VRAM change.
	family := m.Placement.Engine
	if named, ok := p.engines[family]; ok {
		family = named.Type
	}
	ramSensitive := family == "ik_llama.cpp" || config.IsStrata(family) || (family == "llama.cpp" && !m.Placement.Embedding && m.Placement.Hybrid != "gpu")
	var latest time.Time
	if !config.IsStrata(family) {
		cards = slices.Clone(cards)
		for i := range cards {
			if cards[i].Sampled.After(latest) {
				latest = cards[i].Sampled
			}
			cards[i].Sampled = time.Time{}
		}
	}
	profile := *m.Placement
	engine, docker := cfg.Docker[profile.Engine]
	if profile.ManagedDocker != nil {
		engine, docker = *profile.ManagedDocker, true
	}
	named, ok := p.engines[profile.Engine]
	if ok {
		profile.Engine = named.Type
		engine, docker = named.DockerEngine, true
	}
	mapping := cfg.Devices[m.Placement.Engine]
	ik := family == "ik_llama.cpp"
	workerEngine := engine
	if ik {
		// ik lacks llama-fit-params. Use the catalog's matching llama.cpp
		// runtime as a probe, then translate the launch for the fork.
		engine, docker = cfg.Docker["llama.cpp"]
		if !docker || accelerator(engine) == "" || accelerator(engine) != accelerator(workerEngine) {
			return nil, fmt.Errorf("ik_llama.cpp needs a matching CUDA or ROCm llama.cpp Docker fitter")
		}
		mapping = cfg.Devices["llama.cpp"]
		profile.Engine = "llama.cpp"
		profile.Executable = "/app/llama-server"
		profile.MTP = profile.IKMTP
	}
	if profile.Engine == "llama.cpp" && profile.SourceVolume != "" {
		engine.Volumes = append(slices.Clone(engine.Volumes), m.Placement.SourceVolume)
		workerEngine.Volumes = append(slices.Clone(workerEngine.Volumes), m.Placement.SourceVolume)
	}
	env := slices.Concat(named.Env, m.Env)
	if profile.Engine == "llama.cpp" && (ik || profile.MTP != "" && profile.MTP != "auto") {
		env = slices.DeleteFunc(env, func(v string) bool {
			return strings.HasPrefix(v, "LLAMA_ARG_SPEC_") || strings.HasPrefix(v, "LLAMA_ARG_MODEL_DRAFT=")
		})
	}
	payload, err := json.Marshal(map[string]any{"name": id, "model": profile, "port": port, "cards": cards, "idle": idle, "margin": cfg.ReserveMiB, "mapping": mapping, "ik": ik})
	if err != nil {
		return nil, err
	}
	if family != "openvino" && bytes.Equal(p.lastMiss, payload) && (!ramSensitive || !latest.After(p.lastMissSample)) {
		return nil, ctx.Err()
	}
	if !ramSensitive && bytes.Equal(p.evictionInput, payload) {
		// LastUse is excluded from the payload. The router revalidates
		// victims against the current idle snapshot before stopping them.
		return p.evictionPlan, ctx.Err()
	}
	python := m.Placement.Python
	if python == "" {
		python = "python3"
	}
	var cmd *exec.Cmd
	if docker {
		if p.docker == nil {
			p.docker, err = resolveDockerRuntime(ctx, engine, python, id)
			if err != nil {
				return nil, err
			}
		}
		var cleanup func()
		cmd, cleanup, _, err = p.docker.command(ctx, "probe", []string{python, "-c", adapter}, env, payload, 0)
		if err != nil {
			return nil, err
		}
		defer cleanup()
	} else {
		cmd = exec.CommandContext(ctx, python, "-c", adapter)
		cmd.Env = append(os.Environ(), env...)
		cmd.Stdin = bytes.NewReader(payload)
	}
	cancelTree(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s placement: %w: %s", id, err, strings.TrimSpace(stderr.String()))
	}
	var launch Launch
	if err = json.Unmarshal(out, &launch); err != nil {
		return nil, fmt.Errorf("invalid engine plan: %w", err)
	}
	if len(launch.Argv) == 0 {
		p.lastMiss, p.lastMissSample = payload, latest
		return nil, nil
	}
	if family == "openvino" {
		launch.Argv = slices.Insert(launch.Argv, 1, "-c", openvinoWorker)
	}
	launch.Engine = m.Placement.Engine
	launch.engineEnv, launch.plannedEnv = env, true
	launch.docker = p.docker
	if ik {
		if p.worker == nil {
			p.worker, err = resolveDockerRuntime(ctx, workerEngine, python, id)
			if err != nil {
				return nil, err
			}
		}
		launch.docker = p.worker
	}
	if len(launch.Evict) > 0 && !ramSensitive {
		p.evictionInput, p.evictionPlan = payload, &launch
	} else {
		p.lastMiss = nil
		p.evictionInput, p.evictionPlan = nil, nil
	}
	return &launch, nil
}
