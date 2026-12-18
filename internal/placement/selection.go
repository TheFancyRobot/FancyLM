package placement

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/TheFancyRobot/FancyLM/internal/config"
)

func accelerator(d config.DockerEngine) string {
	if d.GPUs != "" {
		return "cuda"
	}
	for _, v := range d.Devices {
		if strings.HasPrefix(v, "/dev/kfd") {
			return "rocm"
		}
	}
	return ""
}

// Keep the operator's default first among equivalent runtimes. A named
// experimental backend is never selected merely because it is installed.
func (p *Planner) candidates(cfg config.GPUPlacement, m *config.ModelPlacement, cards []Card) []string {
	if p.Override != "" && p.Override != "auto" {
		return []string{p.Override}
	}
	if !m.Auto && p.Override == "" && m.GGUF == "" && m.Engine != "llama.cpp" {
		return []string{m.Engine}
	}
	var cpu []string
	if m.OpenVINOPath != "" {
		for name, e := range p.Engines {
			if e.Type == "openvino" {
				cpu = append(cpu, name)
			}
		}
		slices.Sort(cpu)
		if m.CPUOnly || !slices.ContainsFunc(cards, func(c Card) bool { return !c.Stale }) {
			return cpu
		}
	}
	var amd, nvidia bool
	for _, c := range cards {
		if c.Stale {
			continue
		}
		name := strings.ToLower(c.Name)
		amd = amd || strings.Contains(name, "amd") || strings.Contains(name, "radeon")
		nvidia = nvidia || strings.Contains(name, "nvidia") || strings.Contains(name, "geforce")
	}
	base := m.Engine
	if p.Override == "auto" {
		base = "llama.cpp"
	}
	if m.GGUF != "" {
		base = m.GGUFEngine
		if base == "" {
			base = "llama.cpp"
		}
	}
	docker := func(name string) config.DockerEngine {
		if name == "polystrata" && m.ManagedDocker != nil {
			return *m.ManagedDocker
		}
		if e, ok := p.Engines[name]; ok {
			return e.DockerEngine
		}
		return cfg.Docker[name]
	}
	var preferred, rest []string
	add := func(name string) {
		a := accelerator(docker(name))
		if (amd && !nvidia && a == "cuda") || (nvidia && !amd && a == "rocm") {
			return
		}
		if (a == "cuda" && nvidia) || (a == "rocm" && amd) {
			preferred = append(preferred, name)
		} else {
			rest = append(rest, name)
		}
	}
	strata := m.Engine
	if m.GGUF != "" && (!nvidia || amd) && accelerator(docker(strata)) != "cuda" {
		add(strata)
	}
	add(base)
	if base != "llama.cpp" && cfg.Docker["llama.cpp"].Image != "" {
		add("llama.cpp")
	}
	var names []string
	for name, e := range p.Engines {
		if e.Type == "llama.cpp" && name != base && accelerator(e.DockerEngine) != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		add(name)
	}
	if m.GGUF != "" && !slices.Contains(preferred, strata) && !slices.Contains(rest, strata) {
		add(strata)
	}
	return slices.Concat(preferred, rest, cpu)
}

func (p *Planner) Propose(ctx context.Context, cfg config.GPUPlacement, id string, m config.ModelConfig, cards []Card, idle []Resident) (*Launch, error) {
	names := p.candidates(cfg, m.Placement, cards)
	if len(names) == 0 {
		return nil, fmt.Errorf("%s: no configured engine matches the GPU backend", id)
	}
	if p.planners == nil {
		p.planners = make(map[string]*enginePlanner)
	}
	var best *Launch
	var failures []error
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		child := p.planners[name]
		if child == nil {
			child = &enginePlanner{engines: p.Engines}
			p.planners[name] = child
		}
		candidate := m
		profile := *m.Placement
		candidate.Placement = &profile
		profile.Engine = name
		if p.Engines[name].Type == "openvino" {
			profile.Path, profile.Python = profile.OpenVINOPath, "python3"
			candidate.Env = nil
		} else if name == "xolotl" {
			profile.MTP, profile.DraftModel = "", ""
			if m.Placement.Engine != name {
				profile.Executable, profile.Python, profile.FitExecutable = "/xolotl/serve/server.py", "python3", ""
				candidate.Env = nil
			}
		} else if name == "polystrata" {
			profile.MTP = profile.PolyStrataMTP
			profile.DraftModel = ""
		} else if profile.GGUF != "" {
			profile.Path, profile.Executable, profile.Python = profile.GGUF, "", ""
			if cfg.Docker[name].Image != "" || p.Engines[name].Image != "" {
				profile.Executable = "/app/llama-server"
			}
			profile.ManagedDocker = nil
			candidate.Env = profile.GGUFEnv
		}
		launch, err := child.propose(ctx, cfg, id, candidate, cards, idle)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
			continue
		}
		if launch == nil {
			continue
		}
		if len(launch.Evict) == 0 {
			return launch, nil
		}
		if best == nil || len(launch.Evict) < len(best.Evict) {
			best = launch
		}
	}
	if best == nil && len(failures) == len(names) {
		return nil, errors.Join(failures...)
	}
	return best, nil
}
