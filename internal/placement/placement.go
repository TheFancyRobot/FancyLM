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
		used            int64
		usedAt, totalAt time.Time
	}
	cards := map[string]*memory{}
	for _, m := range metrics {
		d := m.Device()
		if m.Source() == config.MonitorTestdataSmi || d.Kind != perf.DeviceGPU || (m.Name() != perf.MetricGPUMemUsed && m.Name() != perf.MetricGPUMemTotal) {
			continue
		}
		c := cards[d.ID]
		if c == nil {
			c = &memory{Card: Card{ID: d.ID, Name: d.Name, Index: d.Index}}
			cards[d.ID] = c
		}
		if m.Name() == perf.MetricGPUMemUsed {
			c.used = int64(m.Value())
			c.usedAt = m.Time()
		} else {
			c.Total = int(m.Value() / (1 << 20))
			c.totalAt = m.Time()
		}
	}
	out := make([]Card, 0, len(cards))
	for _, c := range cards {
		c.Sampled = c.usedAt
		c.Free = max(0, c.Total-int((c.used+(1<<20)-1)/(1<<20)))
		c.Stale = c.Total <= 0 || c.used < 0 || time.Since(c.totalAt) > freshness || time.Since(c.usedAt) > freshness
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
	docker *dockerRuntime
	Argv   []string          `json:"argv"`
	Env    map[string]string `json:"env"`
	Needs  map[string]int    `json:"needs"`
	Evict  []string          `json:"evict"`
}

// WorkerCommand applies the plan in the same environment that produced it.
func (l *Launch) WorkerCommand(ctx context.Context, modelEnv []string) (*exec.Cmd, func(), error) {
	env := slices.Clone(modelEnv)
	for key, value := range l.Env {
		env = append(env, key+"="+value)
	}
	if l.docker != nil {
		return l.docker.command(ctx, "worker", l.Argv, env, nil)
	}
	cmd := exec.CommandContext(ctx, l.Argv[0], l.Argv[1:]...)
	cmd.Env = append(cmd.Environ(), env...)
	return cmd, func() {}, nil
}

// Planner remembers an unsuccessful fit for the duration of one model's cold start.
type Planner struct {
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
	payload, err := json.Marshal(map[string]any{"name": id, "model": m.Placement, "port": port, "cards": cards, "idle": idle, "margin": cfg.ReserveMiB, "mapping": cfg.Devices[m.Placement.Engine]})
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
	if engine, ok := cfg.Docker[m.Placement.Engine]; ok {
		if p.docker == nil {
			p.docker, err = resolveDockerRuntime(ctx, engine, python, id)
			if err != nil {
				return nil, err
			}
		}
		var cleanup func()
		cmd, cleanup, err = p.docker.command(ctx, "probe", []string{python, "-c", adapter}, m.Env, payload)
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
	launch.docker = p.docker
	return &launch, nil
}
