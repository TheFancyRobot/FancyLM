package config

import (
	"testing"

	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/stretchr/testify/require"
)

func TestLoadCatalog_PerModelEdits(t *testing.T) {
	path := writeYAML(t, t.TempDir(), "config.yaml", `
models:
  chat:
    capabilities: {context: 16384, tools: true}
    placement: {engine: polystrata, path: /models/run.json, executable: /serve.py, context: 16384}
    timeouts: {keepalive: 90}
  other:
    cmd: echo ${PORT}
`)
	context, zero := 131072, 0
	file := modellibrary.Model{Engine: "llama.cpp", Path: "/models/library.gguf"}
	lib := modellibrary.Library{Models: []modellibrary.Model{file}, Edits: map[string]modellibrary.ModelEdit{
		"chat":    {Context: &context, Connect: &zero, Advanced: "timeouts: {responseHeader: 400}\nplacement: {gpuCount: 2}"},
		file.ID(): {Context: &context, Advanced: "description: Discovered model"},
		"other":   {Advanced: "cmd: new-command ${PORT}"},
	}}
	cfg, err := LoadCatalog(path, "", lib)
	require.NoError(t, err)
	chat := cfg.Models["chat"]
	require.Equal(t, context, chat.Placement.Context)
	require.Equal(t, context, chat.Capabilities.Context)
	require.True(t, chat.Capabilities.Tools)
	require.True(t, chat.Placement.OverrideContext)
	require.Equal(t, 2, chat.Placement.GPUCount)
	require.Equal(t, 90, chat.Timeouts.KeepAlive)
	require.Equal(t, 400, chat.Timeouts.ResponseHeader)
	require.Zero(t, chat.Timeouts.Connect)
	require.Equal(t, "Discovered model", cfg.Models[file.ID()].Description)
	require.Equal(t, context, cfg.Models[file.ID()].Placement.Context)
	require.Contains(t, cfg.Models["other"].Cmd, "new-command")
	require.NotContains(t, cfg.Models["other"].Cmd, "${PORT}")
	lib.Edits["chat"] = modellibrary.ModelEdit{Advanced: "placement: {parallel: 2}"}
	cfg, err = LoadCatalog(path, "", lib)
	require.NoError(t, err)
	require.Equal(t, 2, cfg.Models["chat"].Placement.Parallel)
	for _, bad := range []modellibrary.ModelEdit{{Context: &zero}, {Advanced: "unknown: true"}, {Advanced: "placement: {parallel: 3}"}, {Advanced: "cmd: bad"}, {Advanced: "description: test\n---\nname: other"}} {
		lib.Edits["chat"] = bad
		_, err = LoadCatalog(path, "", lib)
		require.Error(t, err)
	}
	original, err := LoadConfigSources(path, "")
	require.NoError(t, err)
	require.Equal(t, 16384, original.Models["chat"].Placement.Context)
	require.False(t, original.Models["chat"].Placement.OverrideContext)
}

func TestLoadCatalog_HybridEdits(t *testing.T) {
	path := writeYAML(t, t.TempDir(), "config.yaml", `
models:
  chat:
    placement: {engine: llama.cpp, path: /models/chat.gguf, context: 131072, hybrid: gpu}
  other:
    placement: {engine: vllm, path: /models/other}
`)
	zero, ram, negative := 0, 8192, -1
	edit := modellibrary.ModelEdit{Hybrid: "auto", RAMMiB: &ram, ExpertCacheMiB: &zero}
	cfg, err := LoadCatalog(path, "", modellibrary.Library{Edits: map[string]modellibrary.ModelEdit{"chat": edit}})
	require.NoError(t, err)
	p := cfg.Models["chat"].Placement
	require.Equal(t, "auto", p.Hybrid)
	require.Equal(t, ram, p.RAMMiB)
	require.Equal(t, &zero, p.ExpertCacheMiB)
	for _, bad := range []map[string]modellibrary.ModelEdit{{"other": edit}, {"chat": {Hybrid: "invalid"}}, {"chat": {RAMMiB: &negative}}, {"chat": {ExpertCacheMiB: &negative}}} {
		_, err = LoadCatalog(path, "", modellibrary.Library{Edits: bad})
		require.Error(t, err)
	}
}

func TestConfigProvider_AdvancedModelPrivacy(t *testing.T) {
	path := writeYAML(t, t.TempDir(), "config.yaml", `
models:
  chat:
    cmd: echo ${PORT}
  public:
    cmd: visible ${PORT}
`)
	cfg, err := LoadCatalog(path, "", modellibrary.Library{Edits: map[string]modellibrary.ModelEdit{
		"chat": {Advanced: "cmd: private-command ${PORT}\nenv: [PRIVATE=private-value]"},
	}})
	require.NoError(t, err)
	provider := NewConfigProvider(cfg)
	for _, q := range []string{`{"query":"."}`, `{"query":".models.chat"}`} {
		got := callConfig(t, provider, q).Content
		require.Contains(t, got, "protected model configuration")
		require.NotContains(t, got, "private-command")
		require.NotContains(t, got, "private-value")
	}
	require.Contains(t, callConfig(t, provider, `{"query":".models.public"}`).Content, "visible")
	require.Contains(t, cfg.Models["chat"].Env, "PRIVATE=private-value")
}

func TestLoadCatalog_EditDoesNotChangeAliases(t *testing.T) {
	path := writeYAML(t, t.TempDir(), "config.yaml", `
models:
  chat:
    cmd: echo ${PORT}
    timeouts: &shared {keepalive: 90}
  other:
    cmd: echo ${PORT}
    timeouts: *shared
`)
	cfg, err := LoadCatalog(path, "", modellibrary.Library{Edits: map[string]modellibrary.ModelEdit{"chat": {Advanced: "timeouts: {keepalive: 15}"}}})
	require.NoError(t, err)
	require.EqualValues(t, 15, cfg.Models["chat"].Timeouts.KeepAlive)
	require.EqualValues(t, 90, cfg.Models["other"].Timeouts.KeepAlive)
}
