package polystrata

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPolyStrata_Discovery(t *testing.T) {
	for name, want := range map[string]string{"AMD amdgpu 0x73a1": "hip-rx6000", "AMD Radeon Pro V620": "hip-rx6000", "AMD Radeon RX 7900 XTX": "hip-rx7900", "NVIDIA RTX 5090": "cuda-cuda13", "NVIDIA GeForce RTX 4090": "cuda-cuda12", "Intel Arc": ""} {
		require.Equal(t, want, Hardware(name))
	}
	volumes := []string{"/srv/models:/models", "/home/weights:/models/qwen:rw", "/bad:/opt/strata:ro"}
	require.Equal(t, "/home/weights:/models/qwen:ro", SourceMount("/models/qwen/"+Filename, volumes))
	for _, p := range []string{"/models-other/" + Filename, "/models/../secret/" + Filename, "/models/model.gguf", Source} {
		require.Empty(t, SourceMount(p, volumes))
	}
	require.NotEqual(t, Candidate("a", Source).Key, Candidate("b", Source).Key)
	_, err := Install(context.Background(), "arbitrary", nil, func(string) { t.Fatal("unexpected Docker call") })
	require.ErrorContains(t, err, "unsupported")
	require.Error(t, Runtime{Volume: "unrelated"}.Remove(t.Context()))
}
