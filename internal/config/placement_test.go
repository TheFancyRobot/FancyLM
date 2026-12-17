package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConfig_PolyStrataPlacement(t *testing.T) {
	const src = `startPort: 18100
gpuPlacement:
  devices:
    polystrata: {a: "2", b: "0"}
  docker:
    polystrata: {image: local/polystrata}
models:
  chat:
    placement:
      engine: polystrata
      executable: /opt/serve/server.py
      path: /models/mtp.json
      context: 16384
      gpuCount: 2
      minGpuCount: 1
      vramMiB: 29000
`
	cfg, err := LoadConfigFromReader(strings.NewReader(src))
	require.NoError(t, err)
	require.Equal(t, "gpu", cfg.Routing.Router.Use)
	require.Equal(t, "/health", cfg.Models["chat"].CheckEndpoint)
	require.Equal(t, 1, cfg.Models["chat"].Placement.MinGPUCount)
	require.Equal(t, 29000, cfg.Models["chat"].Placement.VRAMMiB)

	auto := src[strings.Index(src, "models:"):strings.Index(src, "      gpuCount:")]
	for _, extra := range []string{"", "      minGpuCount: 2", "      gpuCount: 3", "      vramMiB: 29000", "      parallel: 2"} {
		_, err := LoadConfigFromReader(strings.NewReader("startPort: 18100\n" + auto + extra))
		require.NoError(t, err)
	}

	for _, tc := range []struct{ old, replacement, want string }{
		{"gpuCount: 2", "gpuCount: 3", "gpuCount"},
		{"gpuCount: 2", "gpuCount: -1", "gpuCount"},
		{"minGpuCount: 1", "minGpuCount: 3", "minGpuCount"},
		{"minGpuCount: 1", "minGpuCount: -1", "minGpuCount"},
		{"vramMiB: 29000", "vramMiB: -1", "vramMiB"},
		{"executable: /opt/serve/server.py", "", "executable"},
		{"context: 16384", "parallel: 2", "on one GPU"},
		{"context: 16384", "parallel: 3", "two-slot"},
		{"    placement:", "    checkEndpoint: \" none \"\n    placement:", "requires a readiness endpoint"},
		{`a: "2"`, `a: "00"`, "ordinal"},
		{"engine: polystrata", "engine: llama.cpp", "only supported by polystrata"},
	} {
		_, err := LoadConfigFromReader(strings.NewReader(strings.Replace(src, tc.old, tc.replacement, 1)))
		require.ErrorContains(t, err, tc.want)
	}
}

func TestConfig_XolotlPlacement(t *testing.T) {
	const src = `
gpuPlacement:
  devices:
    polystrata: {a: "0"}
    xolotl: {a: "1", b: "0"}
  docker:
    xolotl:
      image: local/xolotl
      volumes: ["/weights:/models:ro"]
models:
  chat:
    placement:
      engine: xolotl
      gpuCount: 2
      path: /models/DeepSeek-V4.1-Flash-1214-IQ2_XXS-00001-of-00007.gguf
  existing:
    placement:
      engine: llama.cpp
      path: /models/DeepSeek-V4.1-Flash-1214-IQ2_XXS-00001-of-00007.gguf
`
	cfg, err := LoadConfigFromReader(strings.NewReader(src))
	require.NoError(t, err)
	require.Equal(t, "/xolotl/serve/server.py", cfg.Models["chat"].Placement.Executable)
	require.True(t, cfg.AllowsEngine("existing", "xolotl"))
	require.False(t, cfg.AllowsEngine("existing", "polystrata"))
	cfg.Models["existing"].Placement.Path = "/models2/DeepSeek-V4.1-Flash-1214-IQ2_XXS-00001-of-00007.gguf"
	require.False(t, cfg.AllowsEngine("existing", "xolotl"))

	fileMount := "/weights/first.gguf:/tmp/.." + cfg.Models["chat"].Placement.Path + ":ro"
	cfg, err = LoadConfigFromReader(strings.NewReader(strings.Replace(src, "/weights:/models:ro", fileMount, 1)))
	require.NoError(t, err)
	require.True(t, cfg.AllowsEngine("existing", "xolotl"))

	for _, tc := range []struct{ old, new, want string }{
		{"gpuCount: 2", "gpuCount: 3", "devices.xolotl"},
		{"gpuCount: 2", "parallel: 2", "single-slot"},
		{"gpuCount: 2", "polystrataMtp: on", "requires PolyStrata"},
		{"a: \"1\"", "a: \"-1\"", "ordinal"},
	} {
		_, err := LoadConfigFromReader(strings.NewReader(strings.Replace(src, tc.old, tc.new, 1)))
		require.ErrorContains(t, err, tc.want)
	}
}
