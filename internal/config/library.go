package config

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
)

// Append after macro expansion so directory changes never renumber YAML workers,
// and filenames (including literal dollar signs) are always passed as data.
func (c *Config) addLibraryModels(files []modellibrary.Model) error {
	if len(files) == 0 {
		return nil
	}
	if c.Models == nil {
		c.Models = make(map[string]ModelConfig)
	}
	known := map[modellibrary.Model]bool{}
	names := map[string]bool{}
	ports := map[int]bool{}
	for id, m := range c.Models {
		names[id] = true
		for _, alias := range m.Aliases {
			names[alias] = true
		}
		for alias := range m.Filters.SetParamsByID {
			names[alias] = true
		}
		if p := m.Placement; p != nil && p.Path != "" {
			engine := c.engineType(p.Engine)
			if engine == "" || engine == "auto" || engine == "ik_llama.cpp" {
				engine = "llama.cpp"
			}
			known[modellibrary.Model{Path: modellibrary.Canonical(p.Path), Engine: engine}] = true
		}
		if u, err := url.Parse(m.Proxy); err == nil {
			if port, err := strconv.Atoi(u.Port()); err == nil {
				ports[port] = true
			}
		}
	}
	nextPort := c.StartPort + len(c.Models)
	for _, f := range files {
		key := modellibrary.Model{Path: modellibrary.Canonical(f.Path), Engine: f.Engine}
		if known[key] {
			continue
		}
		id := f.ID()
		if names[id] {
			return fmt.Errorf("library model ID %q already configured", id)
		}
		for ports[nextPort] {
			nextPort++
		}
		if nextPort < 1 || nextPort > 65535 {
			return fmt.Errorf("no available worker port for %s", id)
		}
		mc := defaultModelConfig()
		mc.CmdStop = ""
		mc.Placement = &ModelPlacement{Engine: f.Engine, Path: f.Path}
		mc.Name = f.Name()
		mc.Proxy = fmt.Sprintf("http://127.0.0.1:%d", nextPort)
		c.Models[id] = mc
		known[key], names[id] = true, true
		nextPort++
	}
	return nil
}
