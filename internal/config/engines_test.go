package config

import (
	"strings"
	"testing"

	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/stretchr/testify/require"
)

func TestConfig_NamedEngines(t *testing.T) {
	src := `
engines:
  vk: {type: llama.cpp, image: vulkan, devices: [/dev/dri], env: ["A=1"]}
  hip: {type: llama.cpp, image: rocm}
  fast: {type: vllm, image: vllm}
  other: {type: sglang, image: sglang}
gpuPlacement:
  devices:
    vk: {"pci:0000:01:00.0": Vulkan0}
  docker:
    llama.cpp: {image: default}
models:
  chat:
    placement: {engine: vk, path: /chat.gguf}
  code:
    placement: {engine: fast, path: /code}
  local:
    cmd: python serve.py --port ${PORT}
`
	discovered := modellibrary.Model{Path: "/discovered.gguf", Engine: "llama.cpp"}
	cfg, err := loadConfigFromReader(strings.NewReader(src), []modellibrary.Model{{Path: "/chat.gguf", Engine: "llama.cpp"}, discovered})
	require.NoError(t, err)
	require.Len(t, cfg.Models, 4)
	require.Equal(t, "vk", cfg.Models["chat"].Placement.Engine)
	require.Equal(t, []string{"hip", "vk"}, cfg.EngineOptions("chat"))
	require.Equal(t, []string{"hip", "vk"}, cfg.EngineOptions(discovered.ID()))
	require.Equal(t, []string{"fast", "other"}, cfg.EngineOptions("code"))
	require.Empty(t, cfg.EngineOptions("local"))
	require.Equal(t, "default", cfg.GPUPlacement.Docker["llama.cpp"].Image)
	require.Equal(t, []string{"/dev/dri"}, cfg.Engines["vk"].Devices)
	require.Equal(t, []string{"A=1"}, cfg.Engines["vk"].Env)
}

func TestConfig_RejectInvalidEngines(t *testing.T) {
	for example, want := range map[string]string{
		"engines: {llama.cpp: {type: llama.cpp, image: test}}":       "reserved engine name",
		"engines: {bad/name: {type: llama.cpp, image: test}}":        "reserved engine name",
		"engines: {vk: {type: bogus, image: test}}":                  "unknown engine type",
		"engines: {vk: {type: llama.cpp}}":                           "requires a Docker image",
		"engines: {vk: {type: llama.cpp, image: test, env: [oops]}}": "requires NAME=value",
		"engines: {vk: {type: vllm, image: test}}":                   "supports generation only",
		"engines: {}": "unknown placement engine",
	} {
		_, err := LoadConfigFromReader(strings.NewReader(example + "\nmodels:\n  chat:\n    placement: {path: /chat.gguf, engine: vk, embedding: true}\n"))
		require.ErrorContains(t, err, want, example)
	}
}
