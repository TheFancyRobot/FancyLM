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

type Card struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Index   int       `json:"index"`
	Total   int       `json:"totalMiB"`
	Free    int       `json:"freeMiB"`
	Stale   bool      `json:"stale"`
	Sampled time.Time `json:"sampledAt"`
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
type Launch struct {
	Engine          string `json:"-"`
	engineEnv       []string
	docker          *dockerRuntime
	cudaStartupVRAM atomic.Pointer[map[string]int]
	Argv            []string          `json:"argv"`
	Env             map[string]string `json:"env"`
	Needs           map[string]int    `json:"needs"`
	Evict           []string          `json:"evict"`
	CUDACards       []string          `json:"cudaCards"`
}

// WorkerCommand applies the plan in the same environment that produced it.
func (l *Launch) WorkerCommand(ctx context.Context, modelEnv []string) (cmd *exec.Cmd, cleanup func(), container string, err error) {
	env := slices.Concat(l.engineEnv, modelEnv)
	for key, value := range l.Env {
		env = append(env, key+"="+value)
	}
	if l.docker != nil {
		return l.docker.command(ctx, "worker", l.Argv, env, nil)
	}
	cmd = exec.CommandContext(ctx, l.Argv[0], l.Argv[1:]...)
	cmd.Env = append(cmd.Environ(), env...)
	return cmd, func() {}, "", nil
}

// Planner remembers an unsuccessful fit for the duration of one model's cold start.
type Planner struct {
	Engines  map[string]config.NamedEngine
	lastMiss []byte
	docker   *dockerRuntime
}

func (p *Planner) Propose(ctx context.Context, cfg config.GPUPlacement, id string, m config.ModelConfig, cards []Card, idle []Resident) (*Launch, error) {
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
	// The router checks freshness before and after planning. A later timestamp on
	// an identical reading gives the fitter the same capacity to work with.
	cards = slices.Clone(cards)
	for i := range cards {
		cards[i].Sampled = time.Time{}
	}
	profile := *m.Placement
	engine, docker := cfg.Docker[profile.Engine]
	named, ok := p.Engines[profile.Engine]
	if ok {
		profile.Engine = named.Type
		engine, docker = named.DockerEngine, true
	}
	payload, err := json.Marshal(map[string]any{"name": id, "model": profile, "port": port, "cards": cards, "idle": idle, "margin": cfg.ReserveMiB, "mapping": cfg.Devices[m.Placement.Engine]})
	if err != nil {
		return nil, err
	}
	if bytes.Equal(p.lastMiss, payload) {
		return nil, ctx.Err()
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
		cmd, cleanup, _, err = p.docker.command(ctx, "probe", []string{python, "-c", adapter}, slices.Concat(named.Env, m.Env), payload)
		if err != nil {
			return nil, err
		}
		defer cleanup()
	} else {
		cmd = exec.CommandContext(ctx, python, "-c", adapter)
		cmd.Env = append(os.Environ(), m.Env...)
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
		p.lastMiss = payload
		return nil, nil
	}
	p.lastMiss = nil
	launch.Engine = m.Placement.Engine
	launch.engineEnv = named.Env
	launch.docker = p.docker
	return &launch, nil
}
