package placement

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/stretchr/testify/require"
)

func TestPlacement_Hybrid(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executables require a POSIX shell")
	}
	dir := t.TempDir()
	python, fit := filepath.Join(dir, "python"), filepath.Join(dir, "fit")
	require.NoError(t, os.WriteFile(python, []byte(`#!/usr/bin/env python3
import sys
exec(sys.argv[2].replace("def available_ram_mib():", "def available_ram_mib():\n    return 32000"))
`), 0700))
	require.NoError(t, os.WriteFile(fit, []byte(`#!/usr/bin/env python3
import os, sys
args=sys.argv
if "--help" in args:
    print("--n-cpu-moe --n-cpu-ffn", "" if os.getenv("NO_CACHE") else "--moe-cache-mib")
    sys.exit()
def value(key):
    return int(args[args.index(key)+1]) if key in args else 0
n=value("--n-cpu-moe")+value("--n-cpu-ffn")
cache=0 if os.getenv("IGNORE_CACHE") else value("--moe-cache-mib")
devices=args[args.index("--device")+1].split(",")
for d in devices:
    print(d,(2200-n*100)//len(devices),cache,10)
print("Host",100+n*100,0,0)
`), 0700))
	path := filepath.Join(dir, "model.gguf")
	writeGGUF := func(experts uint32) {
		f, err := os.Create(path)
		require.NoError(t, err)
		_, err = f.WriteString("GGUF")
		require.NoError(t, err)
		for _, v := range []any{uint32(3), uint64(0), uint64(2)} {
			require.NoError(t, binary.Write(f, binary.LittleEndian, v))
		}
		for k, v := range map[string]uint32{"test.block_count": 16, "test.expert_count": experts} {
			require.NoError(t, binary.Write(f, binary.LittleEndian, uint64(len(k))))
			_, err = f.WriteString(k)
			require.NoError(t, err)
			require.NoError(t, binary.Write(f, binary.LittleEndian, uint32(4)))
			require.NoError(t, binary.Write(f, binary.LittleEndian, v))
		}
		require.NoError(t, f.Close())
	}
	writeGGUF(8)
	cfg := config.GPUPlacement{ReserveMiB: 100, Devices: map[string]map[string]string{"llama.cpp": {"a": "GPU0", "b": "GPU1"}}}
	cap := 256
	p := &config.ModelPlacement{Engine: "llama.cpp", Executable: fit, FitExecutable: fit, Python: python, Path: path, Context: 131072, Parallel: 1, ExpertCacheMiB: &cap}
	m := config.ModelConfig{Proxy: "http://localhost:18100", Placement: p}
	a, b := Card{ID: "a", Free: 1650}, Card{ID: "b", Free: 1650}
	plan := func(cards ...Card) *Launch {
		t.Helper()
		var planner Planner
		l, err := planner.Propose(t.Context(), cfg, "chat", m, cards, nil)
		require.NoError(t, err)
		return l
	}
	full := plan(a, b)
	require.NotNil(t, full)
	require.Nil(t, full.Hybrid)
	l := plan(a)
	require.NotNil(t, l)
	require.Equal(t, &HybridPlan{CPULayers: 10, HostMiB: 1103, CacheMiB: 256, MoE: true}, l.Hybrid)
	require.Equal(t, 1469, l.Needs["a"])
	require.Contains(t, l.Argv, "--moe-cache-mib")
	require.Contains(t, l.Argv, "131072")
	var planner Planner
	b.HeldBy = "idle"
	b.Total = 2500
	idle := []Resident{{Model: "idle", Needs: map[string]int{"b": 800}}}
	p.ExpertCacheMiB = nil
	cached, err := planner.Propose(t.Context(), cfg, "chat", m, []Card{a, b}, idle)
	require.NoError(t, err)
	require.NotNil(t, cached)
	require.Empty(t, cached.Evict)
	require.Positive(t, cached.Hybrid.CacheMiB)
	require.LessOrEqual(t, cached.Needs["a"], 1550)
	b.HeldBy = ""
	p.ExpertCacheMiB = &cap
	m.Env = []string{"NO_CACHE=1"}
	require.NotContains(t, plan(a).Argv, "--moe-cache-mib")
	m.Env = []string{"IGNORE_CACHE=1"}
	require.Zero(t, plan(a).Hybrid.CacheMiB)
	m.Env = []string{"LLAMA_ARG_N_CPU_MOE=3"}
	require.Nil(t, plan(a))
	m.Env = nil
	cap = 0
	require.Equal(t, 7, plan(a).Hybrid.CPULayers)
	p.RAMMiB = 500
	require.Nil(t, plan(a))
	p.RAMMiB = 0
	p.Hybrid = "gpu"
	require.Nil(t, plan(a))
	p.Hybrid = "hybrid"
	require.NotNil(t, plan(a, b).Hybrid)
	writeGGUF(0)
	p.ExpertCacheMiB = nil
	dense := plan(a)
	require.Contains(t, dense.Argv, "--n-cpu-ffn")
	require.NotContains(t, dense.Argv, "--moe-cache-mib")
}
