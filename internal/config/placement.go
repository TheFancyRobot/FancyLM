package config

import (
	"fmt"
	"net/url"
	"path"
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
var gpuOrdinal = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
var engineEnv = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*=`)

// IsStrata identifies engines using the single-slot Strata server protocol.
func IsStrata(engine string) bool {
	return engine == "polystrata" || engine == "xolotl"
}

func (c *Config) engineType(name string) string {
	if engine, ok := c.Engines[name]; ok {
		return engine.Type
	}
	return name
}

// SplitEngine selects the device map used by the dashboard's saved GPU split.
// An ordinary GGUF must also be visible in the Xolotl worker before offering it.
func (c *Config) SplitEngine(id string) string {
	p := c.Models[id].Placement
	if p == nil {
		return ""
	}
	if IsStrata(p.Engine) {
		return p.Engine
	}
	if c.engineType(p.Engine) != "llama.cpp" || p.Embedding || p.Parallel != 1 || !path.IsAbs(p.Path) || !deepSeekGGUF.MatchString(path.Base(p.Path)) {
		return ""
	}
	file := path.Clean(p.Path)
	for _, mount := range c.GPUPlacement.Docker["xolotl"].Volumes {
		parts := strings.Split(mount, ":")
		if len(parts) < 2 || !path.IsAbs(parts[1]) {
			continue
		}
		dst := path.Clean(parts[1])
		if file == dst || strings.HasPrefix(file, dst+"/") {
			return "xolotl"
		}
	}
	return ""
}

var deepSeekGGUF = regexp.MustCompile(`(?i)^deepseek-v4[.]1-flash-.*-00001-of-[0-9]{5}[.]gguf$`)

// EngineOptions returns only configured names compatible with the model's
// artifact. vLLM and SGLang share the same checkpoint and launch settings.
func (c *Config) EngineOptions(id string) []string {
	p := c.Models[id].Placement
	if p == nil {
		return nil
	}
	family := c.engineType(p.Engine)
	var names []string
	if family == "llama.cpp" && c.SplitEngine(id) == "xolotl" {
		names = append(names, "xolotl")
	}
	if family == "ik_llama.cpp" {
		family = "llama.cpp"
		names = append(names, "llama.cpp")
	}
	if p.GGUF != "" {
		names = append(names, p.Engine, "llama.cpp")
		family = "llama.cpp"
	}
	for name, engine := range c.Engines {
		if engine.Type == "openvino" && p.OpenVINOPath != "" && !p.CPUOnly {
			names = append(names, name)
		}
		if engine.Type == "ik_llama.cpp" && family == "llama.cpp" && !p.Embedding && p.Parallel == 1 {
			names = append(names, name)
		}
		if engine.Type == family || ((family == "vllm" || family == "sglang") && (engine.Type == "vllm" || engine.Type == "sglang")) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (c *Config) AllowsEngine(id, name string) bool {
	p := c.Models[id].Placement
	return p != nil && ((name == "auto" && (c.SupportsHybrid(id) || p.CPUOnly)) || slices.Contains(c.EngineOptions(id), name) || (name == "llama.cpp" && p.Engine == "llama.cpp"))
}

func (c *Config) validateEngines() error {
	for name, e := range c.Engines {
		if !engineName.MatchString(name) || name == "auto" || name == "llama.cpp" || name == "vllm" || name == "sglang" || name == "simulated" || IsStrata(name) {
			return fmt.Errorf("invalid or reserved engine name %q", name)
		}
		switch e.Type {
		case "llama.cpp", "ik_llama.cpp", "openvino", "vllm", "sglang":
		default:
			return fmt.Errorf("engines.%s: unknown engine type %q", name, e.Type)
		}
		if e.Type == "openvino" && (e.GPUs != "" || len(e.Devices) > 0) {
			return fmt.Errorf("engines.%s: OpenVINO CPU must not request GPUs or devices", name)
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

func (c *Config) SupportsHybrid(id string) bool {
	p := c.Models[id].Placement
	return p != nil && !p.Embedding && (p.Engine == "" || p.GGUF != "" || c.engineType(p.Engine) == "llama.cpp" || c.engineType(p.Engine) == "ik_llama.cpp")
}

type ModelPlacement struct {
	OpenVINOPath  string   `yaml:"openvinoPath" json:"-"`
	CPUOnly       bool     `yaml:"-" json:"-"`
	GGUF          string   `yaml:"gguf" json:"-"`
	DraftModel    string   `yaml:"draftModel" json:"draftModel,omitempty"`
	MTP           string   `yaml:"mtp" json:"mtp,omitempty"`
	IKMTP         string   `yaml:"ikMtp" json:"-"`
	PolyStrataMTP string   `yaml:"polystrataMtp" json:"-"`
	SourceVolume  string   `yaml:"-" json:"-"`
	GGUFEnv       []string `yaml:"-" json:"-"`
	GGUFEngine    string   `yaml:"-" json:"-"`
	Auto          bool     `yaml:"-" json:"-"`

	Hybrid          string        `yaml:"hybrid" json:"hybrid,omitempty"`
	RAMMiB          int           `yaml:"ramMiB" json:"ramMiB,omitempty"`
	ExpertCacheMiB  *int          `yaml:"expertCacheMiB" json:"expertCacheMiB,omitempty"`
	ManagedDocker   *DockerEngine `yaml:"-" json:"-"`
	OverrideContext bool          `yaml:"-" json:"overrideContext,omitempty"`
	Engine          string        `yaml:"engine" json:"engine"`
	Path            string        `yaml:"path" json:"path"`
	Context         int           `yaml:"context" json:"context"`
	Parallel        int           `yaml:"parallel" json:"parallel"`
	Executable      string        `yaml:"executable" json:"executable"`
	FitExecutable   string        `yaml:"fitExecutable" json:"fitExecutable"`
	Python          string        `yaml:"python" json:"python"`
	Embedding       bool          `yaml:"embedding" json:"embedding"`
	GPUCount        int           `yaml:"gpuCount" json:"gpuCount,omitempty"`
	MinGPUCount     int           `yaml:"minGpuCount" json:"minGpuCount,omitempty"`
	VRAMMiB         int           `yaml:"vramMiB" json:"vramMiB,omitempty"`
	SimulatedMiB    int           `yaml:"simulatedMiB" json:"simulatedMiB"`
}

// PolyStrataSplit is the complete set of per-model scheduling overrides.
// A zero value requests automatic sizing even when YAML pins a count.
type PolyStrataSplit struct {
	GPUCount    int `json:"gpuCount,omitempty"`
	MinGPUCount int `json:"minGpuCount,omitempty"`
	VRAMMiB     int `json:"vramMiB,omitempty"`
}

func (p ModelPlacement) Split() PolyStrataSplit {
	return PolyStrataSplit{GPUCount: p.GPUCount, MinGPUCount: p.MinGPUCount, VRAMMiB: p.VRAMMiB}
}

func (p PolyStrataSplit) Validate(cfg GPUPlacement, engine string, parallel int) error {
	if p.GPUCount < 0 || p.VRAMMiB < 0 {
		return fmt.Errorf("gpuCount and vramMiB cannot be negative")
	}
	if parallel == 2 && max(p.GPUCount, p.MinGPUCount) > 1 {
		return fmt.Errorf("two-slot Qwen4 requires placement on one GPU")
	}
	if n := len(cfg.Devices[engine]); n > 0 && max(p.GPUCount, p.MinGPUCount) > n {
		return fmt.Errorf("gpuCount or minGpuCount exceeds gpuPlacement.devices.%s", engine)
	}
	if p.MinGPUCount < 0 || (p.GPUCount > 0 && p.MinGPUCount > p.GPUCount) {
		return fmt.Errorf("minGpuCount cannot be negative or exceed a configured gpuCount")
	}
	return nil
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
		case "llama.cpp", "vllm", "sglang", "simulated", "polystrata", "xolotl":
		default:
			return fmt.Errorf("gpuPlacement.docker: unknown engine %q", engine)
		}
		if strings.TrimSpace(d.Image) == "" || strings.HasPrefix(d.Image, "-") {
			return fmt.Errorf("gpuPlacement.docker.%s.image requires a Docker image reference", engine)
		}
	}
	for engine, mapping := range c.GPUPlacement.Devices {
		switch c.engineType(engine) {
		case "llama.cpp", "sglang", "vllm", "polystrata", "xolotl":
		default:
			return fmt.Errorf("gpuPlacement.devices: unknown engine %q", engine)
		}
		names := make(map[string]bool)
		for id, name := range mapping {
			if strings.TrimSpace(id) == "" || strings.TrimSpace(name) == "" || names[name] || strings.Contains(name, ",") {
				return fmt.Errorf("gpuPlacement.devices.%s: each physical GPU must name a distinct engine device", engine)
			}
			if IsStrata(engine) && !gpuOrdinal.MatchString(name) {
				return fmt.Errorf("gpuPlacement.devices.%s: expected a numeric GPU ordinal, got %q", engine, name)
			}
			names[name] = true
		}
	}
	cpuEngine := ""
	for name, e := range c.Engines {
		if e.Type == "openvino" && (cpuEngine == "" || name < cpuEngine) {
			cpuEngine = name
		}
	}
	managed, needsGPU := false, false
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
		if p.Engine == "" || p.Engine == "auto" {
			p.Auto = true
			p.Engine = "llama.cpp"
			if strings.HasSuffix(p.Path, "/openvino_language_model.xml") {
				p.Engine = cpuEngine
				if p.Engine == "" {
					return fmt.Errorf("%s: configure a named OpenVINO CPU engine for this IR", id)
				}
			}
		}
		if sim != (p.Engine == "simulated") {
			return fmt.Errorf("%s: simulated and physical workers must use separate instances", id)
		}
		family := c.engineType(p.Engine)
		p.CPUOnly = family == "openvino"
		if p.CPUOnly {
			if c.Engines[p.Engine].Type != "openvino" {
				return fmt.Errorf("%s: OpenVINO requires a named Docker engine", id)
			}
			if p.OpenVINOPath != "" || p.Executable != "" || p.FitExecutable != "" {
				return fmt.Errorf("%s: use only placement.path for an OpenVINO IR", id)
			}
			p.OpenVINOPath = p.Path
		} else if p.OpenVINOPath != "" && (cpuEngine == "" || family != "llama.cpp" || !strings.HasSuffix(strings.ToLower(p.Path), ".gguf")) {
			return fmt.Errorf("%s: openvinoPath requires a llama.cpp GGUF and a named OpenVINO engine", id)
		}
		if p.OpenVINOPath != "" {
			if !strings.HasSuffix(p.OpenVINOPath, "/openvino_language_model.xml") || !strings.HasPrefix(p.OpenVINOPath, "/") || p.Context > 131072 || p.Parallel != 1 || p.Embedding {
				return fmt.Errorf("%s: OpenVINO requires an absolute openvino_language_model.xml path, one text slot and context up to 131072", id)
			}
		}
		if !sim && !p.CPUOnly {
			c.Performance.DisableIdlePause = true
		}
		needsGPU = needsGPU || (!p.CPUOnly && (p.OpenVINOPath == "" || (!p.Auto && p.Engine != "llama.cpp")))
		if p.GGUF != "" && (!IsStrata(family) || !strings.HasSuffix(strings.ToLower(p.GGUF), ".gguf")) {
			return fmt.Errorf("%s: gguf requires a PolyStrata or Xolotl profile and a .gguf source", id)
		}
		if family == "ik_llama.cpp" && (p.Embedding || p.Parallel != 1) {
			return fmt.Errorf("%s: ik_llama.cpp requires single-slot generation", id)
		}
		for _, mode := range []string{p.MTP, p.IKMTP, p.PolyStrataMTP} {
			if !slices.Contains([]string{"", "auto", "on", "off"}, mode) {
				return fmt.Errorf("%s: MTP must be auto, on or off", id)
			}
		}
		if (p.MTP != "" || p.IKMTP != "" || p.DraftModel != "") && !c.SupportsHybrid(id) {
			return fmt.Errorf("%s: GGUF drafting requires a generation model", id)
		}
		if p.PolyStrataMTP != "" && family != "polystrata" && (family == "xolotl" || !c.SupportsHybrid(id)) {
			return fmt.Errorf("%s: polystrataMtp requires PolyStrata", id)
		}
		if p.DraftModel != "" && (!strings.HasPrefix(p.DraftModel, "/") || !strings.HasSuffix(strings.ToLower(p.DraftModel), ".gguf")) {
			return fmt.Errorf("%s: draftModel must be an absolute GGUF path", id)
		}
		if p.Hybrid != "" || p.RAMMiB != 0 || p.ExpertCacheMiB != nil {
			if !c.SupportsHybrid(id) {
				return fmt.Errorf("%s: hybrid settings require llama.cpp generation", id)
			}
			if !slices.Contains([]string{"", "auto", "gpu", "hybrid"}, p.Hybrid) {
				return fmt.Errorf("%s: hybrid must be auto, gpu or hybrid", id)
			}
			if p.RAMMiB < 0 || p.RAMMiB > 2147483647 || (p.ExpertCacheMiB != nil && (*p.ExpertCacheMiB < 0 || *p.ExpertCacheMiB > 2147483647)) {
				return fmt.Errorf("%s: RAM and expert cache limits must be nonnegative MiB", id)
			}
		}
		switch family {
		case "simulated":
			if p.SimulatedMiB <= 0 {
				return fmt.Errorf("%s: simulatedMiB must be positive", id)
			}
		case "llama.cpp", "ik_llama.cpp", "openvino", "vllm", "sglang", "polystrata", "xolotl":
			if p.Path == "" {
				return fmt.Errorf("%s: placement.path is required", id)
			}
		default:
			return fmt.Errorf("%s: unknown placement engine %q", id, p.Engine)
		}
		if IsStrata(family) {
			if family == "xolotl" && strings.HasSuffix(strings.ToLower(p.Path), ".gguf") {
				if c.GPUPlacement.Docker[family].Image == "" || p.GGUF != "" || !path.IsAbs(p.Path) {
					return fmt.Errorf("%s: direct Xolotl GGUF preparation requires Docker, an absolute path and no separate gguf", id)
				}
				if p.Executable == "" {
					p.Executable = "/xolotl/serve/server.py"
				}
			}
			if family == "xolotl" && p.Parallel != 1 {
				return fmt.Errorf("%s: xolotl supports single-slot generation only", id)
			}
			if p.Executable == "" || p.Embedding || p.FitExecutable != "" {
				return fmt.Errorf("%s: %s requires placement.executable pointing to server.py and supports text generation", id, family)
			}
			if p.Parallel > 2 {
				return fmt.Errorf("%s: polystrata supports one slot or a two-slot Qwen4 profile on one GPU", id)
			}
			if err := p.Split().Validate(c.GPUPlacement, p.Engine, p.Parallel); err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
		} else if p.GPUCount != 0 || p.MinGPUCount != 0 || p.VRAMMiB != 0 {
			return fmt.Errorf("%s: gpuCount, minGpuCount and vramMiB are only supported by polystrata or xolotl", id)
		}
		if (family == "vllm" || family == "sglang") && (p.Embedding || p.Executable != "" || p.FitExecutable != "") {
			return fmt.Errorf("%s: this engine uses placement.python and supports generation only", id)
		}
		if m.Cmd != "" || m.CmdStop != "" || strings.TrimSpace(m.CheckEndpoint) == "none" {
			return fmt.Errorf("%s: placement manages the foreground command and requires a readiness endpoint", id)
		}
	}
	if sim {
		c.Performance.Disabled = true
	}
	if needsGPU && !sim {
		if c.Performance.Disabled {
			return fmt.Errorf("GPU placement requires performance monitoring")
		}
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
