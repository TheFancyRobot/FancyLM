package config

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// GPUPlacement configures single-host admission. Simulator cards are independent
// of physical devices and can only be used by simulated workers.
type GPUPlacement struct {
	ReserveMiB    int    `yaml:"reserveMiB"`
	WaitSeconds   int    `yaml:"waitSeconds"`
	IdleWorkerURL string `yaml:"idleWorkerURL"`
	SimulatedGPUs []int  `yaml:"simulatedGPUs"`
	// A one-time physical-ID to engine-device mapping for runtimes without PCI discovery.
	Devices map[string]map[string]string `yaml:"devices"`
	Docker  map[string]DockerEngine      `yaml:"docker,omitempty"`
}

// DockerEngine specifies the shared image and device enumeration for probes and workers.
type DockerEngine struct {
	Image   string   `yaml:"image"`
	Volumes []string `yaml:"volumes,omitempty"`
	Devices []string `yaml:"devices,omitempty"`
	GPUs    string   `yaml:"gpus,omitempty"`
}

// NamedEngine gives a Docker runtime its own identity while keeping the
// placement adapter independent of the image and accelerator backend.
type NamedEngine struct {
	Type         string `yaml:"type"`
	DockerEngine `yaml:",inline"`
	Env          []string `yaml:"env,omitempty"`
}

var engineName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var engineEnv = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*=`)

func (c *Config) engineType(name string) string {
	if engine, ok := c.Engines[name]; ok {
		return engine.Type
	}
	return name
}

// EngineOptions returns only configured names compatible with the model's
// artifact. vLLM and SGLang share the same checkpoint and launch settings.
func (c *Config) EngineOptions(id string) []string {
	p := c.Models[id].Placement
	if p == nil {
		return nil
	}
	family := c.engineType(p.Engine)
	var names []string
	for name, engine := range c.Engines {
		if engine.Type == family || ((family == "vllm" || family == "sglang") && (engine.Type == "vllm" || engine.Type == "sglang")) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (c *Config) validateEngines() error {
	for name, e := range c.Engines {
		if !engineName.MatchString(name) || name == "llama.cpp" || name == "vllm" || name == "sglang" || name == "simulated" {
			return fmt.Errorf("invalid or reserved engine name %q", name)
		}
		switch e.Type {
		case "llama.cpp", "vllm", "sglang":
		default:
			return fmt.Errorf("engines.%s: unknown engine type %q", name, e.Type)
		}
		if e.Image == "" || strings.TrimSpace(e.Image) != e.Image || strings.HasPrefix(e.Image, "-") {
			return fmt.Errorf("engines.%s.image requires a Docker image reference", name)
		}
		for _, entry := range e.Env {
			if !engineEnv.MatchString(entry) || strings.ContainsRune(entry, 0) {
				return fmt.Errorf("engines.%s.env requires NAME=value entries", name)
			}
		}
	}
	return nil
}

type ModelPlacement struct {
	Engine        string `yaml:"engine" json:"engine"`
	Path          string `yaml:"path" json:"path"`
	Context       int    `yaml:"context" json:"context"`
	Parallel      int    `yaml:"parallel" json:"parallel"`
	Executable    string `yaml:"executable" json:"executable"`
	FitExecutable string `yaml:"fitExecutable" json:"fitExecutable"`
	Python        string `yaml:"python" json:"python"`
	Embedding     bool   `yaml:"embedding" json:"embedding"`
	SimulatedMiB  int    `yaml:"simulatedMiB" json:"simulatedMiB"`
}

func (c *Config) preparePlacement() error {
	if err := c.validateEngines(); err != nil {
		return err
	}
	sim := len(c.GPUPlacement.SimulatedGPUs) > 0
	for _, size := range c.GPUPlacement.SimulatedGPUs {
		if size <= 0 {
			return fmt.Errorf("simulated GPU capacity must be positive")
		}
	}
	if c.GPUPlacement.ReserveMiB < 0 || c.GPUPlacement.WaitSeconds < 0 || c.GPUPlacement.WaitSeconds > 86400 {
		return fmt.Errorf("gpuPlacement requires nonnegative reserveMiB and waitSeconds between 0 and 86400")
	}
	if endpoint := c.GPUPlacement.IdleWorkerURL; endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || sim {
			return fmt.Errorf("gpuPlacement.idleWorkerURL requires an HTTP endpoint managing the same physical GPUs")
		}
	}
	for engine, d := range c.GPUPlacement.Docker {
		switch engine {
		case "llama.cpp", "vllm", "sglang", "simulated":
		default:
			return fmt.Errorf("gpuPlacement.docker: unknown engine %q", engine)
		}
		if strings.TrimSpace(d.Image) == "" || strings.HasPrefix(d.Image, "-") {
			return fmt.Errorf("gpuPlacement.docker.%s.image requires a Docker image reference", engine)
		}
	}
	for engine, mapping := range c.GPUPlacement.Devices {
		switch c.engineType(engine) {
		case "llama.cpp", "sglang", "vllm":
		default:
			return fmt.Errorf("gpuPlacement.devices: unknown engine %q", engine)
		}
		names := make(map[string]bool)
		for id, name := range mapping {
			if strings.TrimSpace(id) == "" || strings.TrimSpace(name) == "" || names[name] || strings.Contains(name, ",") {
				return fmt.Errorf("gpuPlacement.devices.%s: each physical GPU must name a distinct engine device", engine)
			}
			names[name] = true
		}
	}
	managed := false
	for id, m := range c.Models {
		p := m.Placement
		if p == nil {
			if sim {
				return fmt.Errorf("%s: simulation requires a simulated worker", id)
			}
			continue
		}
		managed = true
		if p.Context == 0 {
			p.Context = 4096
		}
		if p.Parallel == 0 {
			p.Parallel = 1
		}
		if p.Context < 1 || p.Parallel < 1 || p.Context > 1<<26 || p.Parallel > 1024 {
			return fmt.Errorf("%s: invalid placement context or parallelism", id)
		}
		if p.Engine == "" {
			p.Engine = "llama.cpp"
		}
		if sim != (p.Engine == "simulated") {
			return fmt.Errorf("%s: simulated and physical workers must use separate instances", id)
		}
		family := c.engineType(p.Engine)
		switch family {
		case "simulated":
			if p.SimulatedMiB <= 0 {
				return fmt.Errorf("%s: simulatedMiB must be positive", id)
			}
		case "llama.cpp", "vllm", "sglang":
			if p.Path == "" {
				return fmt.Errorf("%s: placement.path is required", id)
			}
		default:
			return fmt.Errorf("%s: unknown placement engine %q", id, p.Engine)
		}
		if (family == "vllm" || family == "sglang") && (p.Embedding || p.Executable != "" || p.FitExecutable != "") {
			return fmt.Errorf("%s: this engine uses placement.python and supports generation only", id)
		}
		if m.Cmd != "" || m.CmdStop != "" || m.CheckEndpoint == "none" {
			return fmt.Errorf("%s: placement manages the foreground command and requires a readiness endpoint", id)
		}
	}
	if sim {
		c.Performance.Disabled = true
	}
	if managed && !sim {
		if c.Performance.Disabled {
			return fmt.Errorf("GPU placement requires performance monitoring")
		}
		c.Performance.DisableIdlePause = true
		if len(c.Performance.Monitors) > 0 {
			liveGPU := false
			for _, mon := range c.Performance.Monitors {
				if mon.Use != MonitorSysmon && mon.Use != MonitorTestdataSmi && !c.Performance.MonitorRequiresActiveModel(mon) {
					liveGPU = true
					break
				}
			}
			if !liveGPU {
				return fmt.Errorf("physical GPU placement requires a GPU monitor that samples when idle")
			}
		}
	}
	if managed && c.Routing.Router.Use == "" && c.Groups == nil && c.Matrix == nil && len(c.Routing.Router.Settings.Groups) == 0 {
		c.Routing.Router.Use = "gpu"
	}
	return nil
}
