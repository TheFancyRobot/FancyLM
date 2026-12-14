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

func TestConfig_EngineProfiles(t *testing.T) {
	src := `
engines:
  fork: {type: ik_llama.cpp, image: custom, gpus: all}
models:
  dual:
    placement: {engine: polystrata, path: /run.json, executable: /server.py, gguf: /src.gguf, mtp: off, ikMtp: on, draftModel: /draft.gguf, polystrataMtp: auto}
  auto:
    placement: {engine: auto, path: /chat.gguf}
  embed:
    placement: {path: /embedding.gguf, embedding: true}
`
	cfg, err := LoadConfigFromReader(strings.NewReader(src))
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"polystrata", "fork", "llama.cpp"}, cfg.EngineOptions("dual"))
	require.True(t, cfg.SupportsHybrid("dual"))
	require.False(t, cfg.AllowsEngine("embed", "fork"))
	require.True(t, cfg.AllowsEngine("auto", "fork"))
	require.False(t, cfg.AllowsEngine("auto", "polystrata"))
	require.Equal(t, "off", cfg.Models["dual"].Placement.MTP)
	_, err = LoadConfigFromReader(strings.NewReader(strings.Replace(src, "ikMtp: on", "ikMtp: invalid", 1)))
	require.ErrorContains(t, err, "MTP must")
}

func TestConfig_OpenVINOPlacement(t *testing.T) {
	const engine = "engines: {intel: {type: openvino, image: local/ov}}\n"
	const model = "models:\n  chat:\n    placement: "
	const ir = "/model/openvino_language_model.xml"
	for _, placement := range []string{
		"{engine: auto, path: " + ir + ", context: 131072}",
		"{path: /chat.gguf, openvinoPath: " + ir + "}",
	} {
		cfg, err := LoadConfigFromReader(strings.NewReader(engine + "performance: {monitors: [{use: sysmon}]}\n" + model + placement))
		require.NoError(t, err)
		require.True(t, cfg.AllowsEngine("chat", "auto"))
		require.True(t, cfg.AllowsEngine("chat", "intel"))
		require.Equal(t, ir, cfg.Models["chat"].Placement.OpenVINOPath)
		if strings.Contains(placement, ".gguf") {
			require.True(t, cfg.Performance.DisableIdlePause)
		}
		require.Equal(t, !strings.Contains(placement, ".gguf"), cfg.Models["chat"].Placement.CPUOnly)
	}
	for _, invalid := range []string{
		model + "{path: " + ir + "}",
		model + "{engine: openvino, path: " + ir + "}",
		model + "{path: /chat.gguf, openvinoPath: " + ir + "}",
		engine + model + "{engine: intel, path: /chat.gguf}",
		engine + model + "{path: " + ir + ", parallel: 2}",
		engine + model + "{path: " + ir + ", context: 131073}",
		engine + model + "{path: " + ir + ", embedding: true}",
		strings.Replace(engine, "image:", "gpus: all, image:", 1) + model + "{path: " + ir + "}",
	} {
		_, err := LoadConfigFromReader(strings.NewReader(invalid))
		require.ErrorContains(t, err, "OpenVINO", invalid)
	}
}
