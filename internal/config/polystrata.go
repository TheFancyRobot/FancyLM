package config

import (
	"fmt"
	"strings"

	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/TheFancyRobot/FancyLM/internal/polystrata"
)

var PolyStrataDownload = modellibrary.Model{Path: polystrata.Source, Engine: "llama.cpp"}

// Keep manually installed engines and the original llama.cpp catalog independent.
func (c *Config) PolyStrataSource(id string) (polystrata.Model, string) {
	p := c.Models[id].Placement
	if p == nil || p.Embedding {
		return polystrata.Model{}, ""
	}
	if p.ManagedDocker != nil {
		return polystrata.Model{}, p.ManagedDocker.Volumes[0]
	}
	name := p.Engine
	if name == "" || name == "auto" {
		name = "llama.cpp"
	}
	if c.engineType(name) != "llama.cpp" {
		return polystrata.Model{}, ""
	}
	engine := c.GPUPlacement.Docker[name]
	if named, ok := c.Engines[name]; ok {
		engine = named.DockerEngine
	}
	return polystrata.Candidate(id, p.Path), polystrata.SourceMount(p.Path, engine.Volumes)
}

func (c *Config) applyPolyStrata(library modellibrary.Library) error {
	r := library.PolyStrata
	if r == nil || r.Volume == "" {
		return nil
	}
	for id, path := range r.Bindings {
		model, mount := c.PolyStrataSource(id)
		download := id == PolyStrataDownload.ID() && path == polystrata.Source
		if (!download && mount == "") || model.Source != path {
			continue
		}
		m := c.Models[id]
		if slots := library.Edits[id].Parallel; slots != nil && *slots != 1 {
			return fmt.Errorf("%s: managed PolyStrata requires parallel to be 1", id)
		}
		if m.Placement.OpenVINOPath != "" {
			return fmt.Errorf("%s: managed PolyStrata requires Qwen, incompatible with the Gemma openvinoPath export", id)
		}
		d := &DockerEngine{Image: polystrata.Image, Volumes: []string{r.Mount()}}
		if !download {
			d.Volumes = append([]string{mount}, d.Volumes...)
		}
		if strings.HasPrefix(r.Variant, "hip-") {
			d.Devices = []string{"/dev/kfd", "/dev/dri"}
		} else {
			d.GPUs = "all"
		}
		context := 131072
		if m.Placement.OverrideContext {
			context = m.Placement.Context
		}
		base := m.Placement
		m.Placement = &ModelPlacement{GGUF: path, GGUFEnv: m.Env, GGUFEngine: base.Engine,
			Hybrid: base.Hybrid, RAMMiB: base.RAMMiB, ExpertCacheMiB: base.ExpertCacheMiB,
			MTP: base.MTP, IKMTP: base.IKMTP, PolyStrataMTP: base.PolyStrataMTP, DraftModel: base.DraftModel,
			Engine: "polystrata", ManagedDocker: d, Context: context, Parallel: 1, OverrideContext: true,
			Path: polystrata.Root + "/models/" + model.Key + "/run.json", Executable: polystrata.Root + "/source/terminal/serve/server.py"}
		if download {
			m.Placement.SourceVolume = r.Mount()
		}
		if m.Placement.GGUFEngine == "auto" {
			m.Placement.GGUFEngine = "llama.cpp"
		}
		m.Env = polystrata.Environment()
		m.Capabilities.In = []string{"text"}
		m.Capabilities.Context = context
		c.Models[id] = m
	}
	return nil
}
