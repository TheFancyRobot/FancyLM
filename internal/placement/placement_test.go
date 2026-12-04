package placement

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mostlygeek/llama-swap/internal/config"
	"github.com/mostlygeek/llama-swap/internal/perf"
	"github.com/stretchr/testify/require"
)

func TestPlacement_Inventory(t *testing.T) {
	now := time.Now()
	card := perf.Device{ID: "pci:0000:01:00.0", Kind: perf.DeviceGPU}
	samples := []perf.Metric{
		perf.NewMetricAt(perf.MetricGPUMemTotal, card, 8192<<20, perf.UnitBytes, now),
		perf.NewMetricAt(perf.MetricGPUMemUsed, card, 200<<20+1, perf.UnitBytes, now),
	}
	got := Inventory(samples, time.Minute)
	require.Len(t, got, 1)
	require.Equal(t, 7991, got[0].Free)
	require.False(t, got[0].Stale)
	require.True(t, Inventory(samples[:1], time.Minute)[0].Stale)
	require.True(t, Inventory(samples, -time.Second)[0].Stale)
}

func TestPlacement_EngineContracts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux engine launch contracts use a POSIX fit executable")
	}
	dir := t.TempDir()
	// Stub only the engine-specific probe. All admission and command construction uses the real adapter.
	fit := filepath.Join(dir, "fit")
	require.NoError(t, os.WriteFile(fit, []byte("#!/bin/sh\nprintf 'CUDA0 100 20 30\\nCUDA1 100 20 30\\n'\n"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"model_type":"llama","num_attention_heads":8,"hidden_size":512,"num_hidden_layers":2,"num_key_value_heads":4}`), 0600))
	header := []byte(`{"weights":{"dtype":"F16","shape":[4],"data_offsets":[0,8]}}`)
	shard := binary.LittleEndian.AppendUint64(nil, uint64(len(header)))
	shard = append(shard, header...)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "model.safetensors"), append(shard, make([]byte, 8)...), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "torch.py"), []byte("class version: hip = None\n"), 0600))
	cards := []Card{{ID: "pci:a", Name: "card", Total: 8192, Free: 8000}, {ID: "pci:b", Name: "card", Total: 8192, Free: 6000}}
	for _, engine := range []string{"llama.cpp", "vllm", "sglang"} {
		t.Run(engine, func(t *testing.T) {
			mapping := map[string]string{"pci:a": "3", "pci:b": "1"}
			if engine == "llama.cpp" {
				mapping = map[string]string{"pci:a": "CUDA0", "pci:b": "CUDA1"}
			}
			cfg := config.GPUPlacement{ReserveMiB: 512, Devices: map[string]map[string]string{engine: mapping}}
			mc := config.ModelConfig{Proxy: "http://127.0.0.1:18100", Env: []string{"PYTHONPATH=" + dir}, Placement: &config.ModelPlacement{Engine: engine, Context: 1024, Parallel: 2, Path: dir, FitExecutable: fit}}
			if engine == "llama.cpp" {
				mc.Env = append(mc.Env, "LLAMA_ARG_BATCH=2048", "LLAMA_ARG_UBATCH=1024")
			}
			launch, err := Propose(context.Background(), cfg, "chat", mc, cards, nil)
			require.NoError(t, err)
			require.NotNil(t, launch)
			require.Len(t, launch.Needs, 1)
			require.Positive(t, launch.Needs["pci:a"])
			require.Contains(t, launch.Argv, "18100")
			require.Contains(t, launch.Argv, "chat")
			if engine == "llama.cpp" {
				require.Equal(t, 153, launch.Needs["pci:a"])
				require.Contains(t, launch.Argv, "CUDA0")
				require.Contains(t, strings.Join(launch.Argv, " "), "-b 2048 -ub 1024")
			} else {
				require.Equal(t, "3", launch.Env["CUDA_VISIBLE_DEVICES"])
			}
		})
	}
}
