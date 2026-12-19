package config

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/require"
)

func TestConfig_TopLevelAliases(t *testing.T) {
	cfg, err := LoadConfigFromReader(strings.NewReader(`
models:
  local:
    cmd: echo ${PORT}
    aliases: [short]
peers:
  remote:
    proxy: http://example.com
aliases:
  fancylm:text:large: local
  chat: short
  vision: remote/vision
  remote/reserved: local
tailcat:
  models: [chat, vision]
`))
	require.NoError(t, err)
	for name, want := range map[string]string{
		"fancylm:text:large": "local", "chat": "local", "short": "local", "vision": "remote/vision",
	} {
		got, found := cfg.ResolveBaseModel(name)
		require.True(t, found, name)
		require.Equal(t, want, got)
	}
	dropped, _ := cfg.SetDiscoveredPeerModels("remote", []DiscoveredPeerModel{{ID: "reserved"}, {ID: "vision"}})
	require.Equal(t, []string{"remote/reserved"}, dropped)
}

func TestConfig_InvalidTopLevelAliases(t *testing.T) {
	const base = `
models:
  local:
    cmd: echo ${PORT}
    aliases: [short]
    filters:
      setParamsByID:
        fast: {temperature: 0}
peers:
  remote:
    proxy: http://example.com
    models: [model]
selectors:
  pick:
    strategy: pin
    targets: [local]
aliases:
`
	for _, tc := range []struct{ entry, want string }{
		{`" ": local`, "invalid alias name"},
		{`"bad\nname": local`, "invalid alias name"},
		{"chat: ~", "invalid target"},
		{"chat: missing", "unknown model"},
		{"local: remote/model", "existing model ID"},
		{"short: local", "existing model alias"},
		{"fast: local", "existing model alias"},
		{"pick: local", "conflicts with a selector"},
		{"remote/model: local", "fully qualified peer model name"},
		{"chat: chat", "alias chaining"},
		{"chat: other\n  other: local", "alias chaining"},
	} {
		t.Run(tc.entry, func(t *testing.T) {
			_, err := LoadConfigFromReader(strings.NewReader(base + "  " + tc.entry))
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestLoadConfigSources_DuplicateTopLevelAliases(t *testing.T) {
	dir := t.TempDir()
	writeYAML(t, dir, "a.yaml", "aliases: {chat: local}\n")
	writeYAML(t, dir, "b.yaml", "aliases: {chat: local}\n")
	_, err := LoadConfigSources("", dir)
	require.ErrorContains(t, err, `duplicate aliases "chat"`)
}

func TestConfig_TopLevelAliasLibraryDiscovery(t *testing.T) {
	model := modellibrary.Model{Engine: "llama.cpp", Path: "/models/Chat.gguf"}
	path := writeYAML(t, t.TempDir(), "config.yaml", "aliases:\n  chat: "+model.ID()+"\nselectors:\n  pick:\n    strategy: warm\n    targets: [chat]\n")
	_, err := LoadConfigSources(path, "")
	require.NoError(t, err)
	cfg, err := LoadConfigSources(path, "", model)
	require.NoError(t, err)
	_, id, found := cfg.FindConfig("chat")
	require.True(t, found)
	require.Equal(t, model.ID(), id)
}

func TestConfig_AliasNameSchema(t *testing.T) {
	data, err := os.ReadFile("../../config-schema.json")
	require.NoError(t, err)
	var schema jsonschema.Schema
	require.NoError(t, json.Unmarshal(data, &schema))
	names, err := schema.Properties["aliases"].PropertyNames.Resolve(nil)
	require.NoError(t, err)
	require.NoError(t, names.Validate("chat fast"))
	for _, name := range []string{"bad\tname", "bad\nname", "bad\x7fname", "bad\u0085name", " bad", "bad "} {
		require.Error(t, names.Validate(name), "%q", name)
	}
}
