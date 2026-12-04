package config

import (
	"strings"
	"testing"

	"github.com/mostlygeek/llama-swap/internal/modellibrary"
	"github.com/stretchr/testify/require"
)

func TestConfig_LibraryAddsOnlyNewArtifacts(t *testing.T) {
	src := `startPort: 8900
globalTTL: 45
models:
  curated:
    name: Chosen settings
    placement: {path: /models/curated.gguf, context: 8192}
  reserved:
    proxy: http://localhost:8902
`
	f := modellibrary.Model{Path: "/elsewhere/Model ${PORT}.gguf", Engine: "llama.cpp"}
	cfg, err := loadConfigFromReader(strings.NewReader(src), []modellibrary.Model{f, {Path: "/models/curated.gguf", Engine: "llama.cpp"}})
	require.NoError(t, err)
	require.Len(t, cfg.Models, 3)
	require.Equal(t, "http://127.0.0.1:8900", cfg.Models["curated"].Proxy)
	require.Equal(t, 8192, cfg.Models["curated"].Placement.Context)
	m, _, ok := cfg.FindConfig(f.ID())
	require.True(t, ok)
	require.Equal(t, "http://127.0.0.1:8903", m.Proxy)
	require.Equal(t, f.Path, m.Placement.Path)
	require.Equal(t, 4096, m.Placement.Context)
	require.Equal(t, 45, m.UnloadAfter)
	require.Equal(t, "/health", m.CheckEndpoint)
}
