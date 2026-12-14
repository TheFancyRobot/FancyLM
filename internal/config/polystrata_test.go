package config

import (
	"testing"

	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/TheFancyRobot/FancyLM/internal/polystrata"
	"github.com/stretchr/testify/require"
)

func TestLoadCatalog_ManagedPolyStrata(t *testing.T) {
	source := "/models/" + polystrata.Filename
	path := writeYAML(t, t.TempDir(), "config.yaml", `
gpuPlacement:
  docker:
    llama.cpp: {image: test, volumes: ["/srv/models:/models:rw"]}
    polystrata: {image: manual}
models:
  local:
    env: ["LLAMA_ARG_BATCH=512"]
    placement: {engine: llama.cpp, path: `+source+`, context: 262144, parallel: 2}
  manual:
    placement: {engine: polystrata, path: /profile.json, executable: /server.py}
`)
	r := &polystrata.Runtime{Volume: "fancylm-strata-test", Variant: "hip-rx6000", Bindings: map[string]string{"local": source, PolyStrataDownload.ID(): polystrata.Source}}
	lib := modellibrary.Library{PolyStrata: r}
	cfg, err := LoadCatalog(path, "", lib)
	require.NoError(t, err)
	m := cfg.Models["local"]
	require.Equal(t, "polystrata", m.Placement.Engine)
	require.Equal(t, 1, m.Placement.Parallel)
	require.Equal(t, 131072, m.Capabilities.Context)
	require.Equal(t, polystrata.Environment(), m.Env)
	require.Equal(t, []string{"/srv/models:/models:ro", r.Mount()}, m.Placement.ManagedDocker.Volumes)
	require.Equal(t, []string{r.Mount()}, cfg.Models[PolyStrataDownload.ID()].Placement.ManagedDocker.Volumes)
	require.Nil(t, cfg.Models["manual"].Placement.ManagedDocker)
	require.Equal(t, "manual", cfg.GPUPlacement.Docker["polystrata"].Image)
	context := 196608
	lib.Edits = map[string]modellibrary.ModelEdit{"local": {Context: &context}}
	cfg, err = LoadCatalog(path, "", lib)
	require.NoError(t, err)
	require.Equal(t, context, cfg.Models["local"].Placement.Context)
	slots := 2
	lib.Edits["local"] = modellibrary.ModelEdit{Parallel: &slots}
	_, err = LoadCatalog(path, "", lib)
	require.ErrorContains(t, err, "requires parallel to be 1")
	r.Bindings = nil
	lib.Edits = nil
	cfg, err = LoadCatalog(path, "", lib)
	require.NoError(t, err)
	require.NotContains(t, cfg.Models, PolyStrataDownload.ID())
	require.Equal(t, "llama.cpp", cfg.Models["local"].Placement.Engine)
	require.Equal(t, 262144, cfg.Models["local"].Placement.Context)
	require.Equal(t, []string{"LLAMA_ARG_BATCH=512"}, cfg.Models["local"].Env)
}

func TestConfig_PolyStrataRejectsOpenVINOExport(t *testing.T) {
	source := "/models/" + polystrata.Filename
	cfg := Config{GPUPlacement: GPUPlacement{Docker: map[string]DockerEngine{"llama.cpp": {Volumes: []string{"/srv:/models:ro"}}}}, Models: map[string]ModelConfig{
		"chat": {Placement: &ModelPlacement{Path: source, OpenVINOPath: "/gemma/openvino_language_model.xml"}},
	}}
	err := cfg.applyPolyStrata(modellibrary.Library{PolyStrata: &polystrata.Runtime{Volume: "installed", Bindings: map[string]string{"chat": source}}})
	require.ErrorContains(t, err, "openvinoPath")
}
