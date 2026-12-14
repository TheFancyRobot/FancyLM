package placement

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/perf"
	"github.com/stretchr/testify/require"
)

func TestPlacement_NamedEngine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake Docker CLI requires a POSIX shell")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FRAMES", filepath.Join(dir, "frames"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(`#!/bin/sh
case "$1" in
  container) echo router ;;
  image) [ "$6" = vulkan ] && echo pinned ;;
  run)
    case "$*" in *"--device /dev/dri"*"-- pinned "*) ;; *) exit 2 ;; esac
    IFS= read -r frame && printf '%s\n' "$frame" >> "$FRAMES"
    echo '{"argv":["serve"],"env":{"PLAN":"1"}}' ;;
  rm) ;;
  *) exit 1 ;;
esac
`), 0755))
	model := config.ModelConfig{
		Proxy: "http://localhost:8081", Env: []string{"MODE=model"},
		Placement: &config.ModelPlacement{Engine: "vk", Path: "/chat.gguf"},
	}
	p := Planner{Engines: map[string]config.NamedEngine{
		"vk": {Type: "llama.cpp", Env: []string{"MODE=engine"},
			DockerEngine: config.DockerEngine{Image: "vulkan", Devices: []string{"/dev/dri"}}},
	}}
	cfg := config.GPUPlacement{Devices: map[string]map[string]string{"vk": {"card": "Vulkan0"}}}
	launch, err := p.Propose(t.Context(), cfg, "chat", model, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, launch)
	require.Equal(t, "vk", launch.Engine)
	require.Equal(t, "vk", model.Placement.Engine)
	cmd, cleanup, _, err := launch.WorkerCommand(t.Context(), model.Env)
	require.NoError(t, err)
	defer cleanup()
	require.NoError(t, cmd.Run())

	f, err := os.Open(os.Getenv("FRAMES"))
	require.NoError(t, err)
	defer f.Close()
	var probe, worker struct {
		Env   []string
		Input string
	}
	dec := json.NewDecoder(f)
	require.NoError(t, dec.Decode(&probe))
	require.NoError(t, dec.Decode(&worker))
	require.Equal(t, []string{"MODE=engine", "MODE=model"}, probe.Env)
	require.Equal(t, []string{"MODE=engine", "MODE=model", "PLAN=1"}, worker.Env)
	var plan struct {
		Model   config.ModelPlacement
		Mapping map[string]string
	}
	require.NoError(t, json.Unmarshal([]byte(probe.Input), &plan))
	require.Equal(t, "llama.cpp", plan.Model.Engine)
	require.Equal(t, cfg.Devices["vk"], plan.Mapping)
}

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

func TestPlacement_InventoryPrefersReportedFree(t *testing.T) {
	now := time.Now()
	card := perf.Device{ID: "pci:0000:02:00.0", Kind: perf.DeviceGPU}
	samples := []perf.Metric{
		perf.NewMetricAt(perf.MetricGPUMemTotal, card, 16380<<20, perf.UnitBytes, now),
		perf.NewMetricAt(perf.MetricGPUMemUsed, card, 0, perf.UnitBytes, now),
	}
	free := perf.NewMetricAt(perf.MetricGPUMemFree, card, 15999<<20, perf.UnitBytes, now)
	got := Inventory(append(samples, free), time.Minute)
	require.Len(t, got, 1)
	require.Equal(t, 15999, got[0].Free)
	require.Equal(t, free.Time(), got[0].Sampled)
	require.False(t, got[0].Stale)
	newer := perf.NewMetricAt(perf.MetricGPUMemUsed, card, 12000<<20, perf.UnitBytes, now.Add(time.Millisecond))
	require.True(t, Inventory([]perf.Metric{samples[0], newer, free}, time.Minute)[0].Stale)
	full := perf.NewMetricAt(perf.MetricGPUMemFree, card, 0, perf.UnitBytes, now)
	require.Zero(t, Inventory(append(samples, full), time.Minute)[0].Free)
}

func TestPlacement_RebalancesLayerSplit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fit probe uses a POSIX executable")
	}
	fit := filepath.Join(t.TempDir(), "fit")
	require.NoError(t, os.WriteFile(fit, []byte(`#!/usr/bin/env python3
import sys
args = sys.argv
devices = args[args.index("--device") + 1].split(",")
shares = list(map(float, args[args.index("--tensor-split") + 1].split(","))) if len(devices) > 1 else [1]
for device, share in zip(devices, shares):
    print(device, round(32000 * share / sum(shares)), 0, 1700 if device == "GPU1" else 0)
`), 0700))
	cfg := config.GPUPlacement{
		ReserveMiB: 1024,
		Devices:    map[string]map[string]string{"llama.cpp": {"a": "GPU0", "b": "GPU1", "c": "GPU2"}},
	}
	mc := config.ModelConfig{
		Proxy: "http://localhost:18100",
		Placement: &config.ModelPlacement{
			Engine: "llama.cpp", FitExecutable: fit, Path: "test.gguf", Context: 159744, Parallel: 1,
		},
	}
	cards := []Card{{ID: "a", Free: 30687}, {ID: "b", Free: 10244}, {ID: "c", Free: 9041}}
	var planner Planner
	launch, err := planner.Propose(context.Background(), cfg, "chat", mc, cards, nil)
	require.NoError(t, err)
	require.NotNil(t, launch)
	require.Len(t, launch.Needs, 2)
	require.Contains(t, launch.Argv, "GPU0,GPU1")
	require.NotContains(t, launch.Needs, "c")
	splitIndex := slices.Index(launch.Argv, "--tensor-split")
	require.NotEqual(t, -1, splitIndex)
	shares := strings.Split(launch.Argv[splitIndex+1], ",")
	require.Len(t, shares, 2)
	a, err := strconv.ParseFloat(shares[0], 64)
	require.NoError(t, err)
	b, err := strconv.ParseFloat(shares[1], 64)
	require.NoError(t, err)
	require.Greater(t, a/(a+b), 29663.0/(29663+9220))
	require.LessOrEqual(t, launch.Needs["a"], 29663)
	require.LessOrEqual(t, launch.Needs["b"], 9220)
}

func TestPlacement_RechecksMissWhenCapacityOrIdleWorkersChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("logging Python wrapper uses a POSIX shell")
	}
	dir := t.TempDir()
	python := filepath.Join(dir, "python")
	log := filepath.Join(dir, "calls")
	require.NoError(t, os.WriteFile(python, []byte("#!/bin/sh\necho called >>\"$PROBE_LOG\"\nexec python3 \"$@\"\n"), 0700))
	mc := config.ModelConfig{
		Proxy:     "http://localhost:18100",
		Env:       []string{"PROBE_LOG=" + log},
		Placement: &config.ModelPlacement{Engine: "simulated", Python: python, SimulatedMiB: 120},
	}
	cards := []Card{{ID: "a", Total: 200, Free: 100, Sampled: time.Now()}}
	var planner Planner
	plan := func(idle []Resident) *Launch {
		launch, err := planner.Propose(context.Background(), config.GPUPlacement{}, "chat", mc, cards, idle)
		require.NoError(t, err)
		return launch
	}
	require.Nil(t, plan(nil))
	cards[0].Sampled = cards[0].Sampled.Add(time.Second)
	require.Nil(t, plan(nil))
	calls, err := os.ReadFile(log)
	require.NoError(t, err)
	require.Equal(t, "called\n", string(calls))
	cards[0].Free++
	require.Nil(t, plan(nil))
	idle := []Resident{{Model: "idle", Needs: map[string]int{"a": 30}}}
	launch := plan(idle)
	require.NotNil(t, launch)
	require.Equal(t, []string{"idle"}, launch.Evict)

	// A request arrived during the probe and finished before the next
	// idle snapshot. Neither transition should require another probe.
	require.Nil(t, plan(nil))
	idle[0].LastUse = time.Now()
	cards[0].Sampled = time.Now()
	require.Equal(t, launch, plan(idle))
	calls, err = os.ReadFile(log)
	require.NoError(t, err)
	require.Equal(t, 3, strings.Count(string(calls), "called\n"))
	idle[0].Needs["a"] = 10
	require.Nil(t, plan(idle))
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
			var planner Planner
			launch, err := planner.Propose(context.Background(), cfg, "chat", mc, cards, nil)
			require.NoError(t, err)
			require.NotNil(t, launch)
			require.Len(t, launch.Needs, 1)
			require.Positive(t, launch.Needs["pci:a"])
			require.Contains(t, launch.Argv, "18100")
			require.Contains(t, launch.Argv, "chat")
			if engine == "llama.cpp" {
				require.Equal(t, 281, launch.Needs["pci:a"])
				require.Equal(t, []string{"pci:a"}, launch.CUDACards)
				require.Contains(t, launch.Argv, "CUDA0")
				require.Contains(t, strings.Join(launch.Argv, " "), "-b 2048 -ub 1024")
				limited := []Card{{ID: "pci:a", Total: 8192, Free: 700}}
				launch, err = planner.Propose(t.Context(), cfg, "chat", mc, limited, nil)
				require.NoError(t, err)
				require.Nil(t, launch)
			} else {
				require.Empty(t, launch.CUDACards)
				require.Equal(t, "3", launch.Env["CUDA_VISIBLE_DEVICES"])
			}
		})
	}
}

func TestPlacement_CUDAProcessMemory(t *testing.T) {
	output := `12, 00000000:02:00.0, 110
34, 00000000:02:00.0, 4
34, 00000000:03:00.0, 16
56, 00000000:02:00.0, 512
12, 00000000:04:00.0, 256
12, 00000000:03:00.0, [N/A]
malformed`
	usage := cudaProcessMemory(cudaProcesses(output), []string{"12", "34"}, []string{"pci:0000:02:00.0", "pci:0000:03:00.0"})
	require.Equal(t, map[string]int{"pci:0000:02:00.0": 114, "pci:0000:03:00.0": 16}, usage)
}

func TestPlacement_SmallestWholeIdleWorkersFirst(t *testing.T) {
	cfg := config.GPUPlacement{}
	model := config.ModelConfig{Proxy: "http://localhost:18100", Placement: &config.ModelPlacement{Engine: "simulated", SimulatedMiB: 5000}}
	var planner Planner
	plan := func(cards []Card, idle ...Resident) []string {
		t.Helper()
		l, err := planner.Propose(t.Context(), cfg, "target", model, cards, idle)
		require.NoError(t, err)
		require.NotNil(t, l)
		return l.Evict
	}
	cards := []Card{{ID: "a", Total: 10000}, {ID: "b", Total: 10000}, {ID: "c", Total: 10000}}
	require.Equal(t, []string{"small"}, plan(cards,
		Resident{Model: "large", Needs: map[string]int{"a": 4000, "b": 4000}},
		Resident{Model: "small", Needs: map[string]int{"c": 5500}}))
	require.Equal(t, []string{"tiny", "small"}, plan(cards,
		Resident{Model: "large", Needs: map[string]int{"a": 7000}},
		Resident{Model: "small", Needs: map[string]int{"b": 3500}},
		Resident{Model: "tiny", Needs: map[string]int{"c": 2000}}))
	require.Equal(t, []string{"enough"}, plan(cards,
		Resident{Model: "redundant", Needs: map[string]int{"a": 100}},
		Resident{Model: "enough", Needs: map[string]int{"a": 6000}}))
	require.Equal(t, []string{"older"}, plan(cards,
		Resident{Model: "older", Needs: map[string]int{"a": 6000}},
		Resident{Model: "newer", Needs: map[string]int{"b": 6000}}))
}

func TestPlacement_ROCmFitIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fit probe uses a POSIX executable")
	}
	fit := filepath.Join(t.TempDir(), "fit")
	require.NoError(t, os.WriteFile(fit, []byte(`#!/usr/bin/env python3
import os,sys
mask=os.environ["HIP_VISIBLE_DEVICES"]
devices=sys.argv[sys.argv.index("--device")+1]
assert (mask, devices) in [("3","ROCm0"),("1","ROCm0"),("1,3","ROCm1,ROCm0")], (mask,devices)
for device in devices.split(","):
    print(device, 35000 if mask=="3" or (mask=="1" and os.getenv("SPLIT")) else 14000, 0, 0)
`), 0700))
	cfg := config.GPUPlacement{Devices: map[string]map[string]string{"llama.cpp": {"a": "ROCm2", "b": "ROCm1", "held": "ROCm0"}}}
	model := config.ModelConfig{Proxy: "http://localhost:18100", Env: []string{"HIP_VISIBLE_DEVICES=0,1,3"}, Placement: &config.ModelPlacement{
		Engine: "llama.cpp", FitExecutable: fit, Path: "test.gguf", Context: 131072, Parallel: 1,
	}}
	cards := []Card{{ID: "a", Free: 30000}, {ID: "b", Free: 30000}, {ID: "held", HeldBy: "qwen38", Free: 30704}}
	var planner Planner
	l, err := planner.Propose(t.Context(), cfg, "chat", model, cards, nil)
	require.NoError(t, err)
	require.NotNil(t, l)
	require.Equal(t, map[string]int{"b": 14003}, l.Needs)
	require.Equal(t, "1", l.Env["HIP_VISIBLE_DEVICES"])
	require.Contains(t, l.Argv, "ROCm0")
	model.Env = append(model.Env, "SPLIT=1")
	l, err = planner.Propose(t.Context(), cfg, "chat", model, cards, nil)
	require.NoError(t, err)
	require.NotNil(t, l)
	require.Equal(t, "1,3", l.Env["HIP_VISIBLE_DEVICES"])
	require.Contains(t, l.Argv, "ROCm1,ROCm0")
}

func TestPlacement_ServerFitAdmission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fit probe uses a POSIX executable")
	}
	fit := filepath.Join(t.TempDir(), "fit")
	require.NoError(t, os.WriteFile(fit, []byte(`#!/bin/sh
if [ "$1" = --help ]; then
    [ "$FIT_MODE" = legacy ] || printf '%s\n' '  --fit-server-print    print server memory'
    exit 0
fi
for arg do
    if [ "$arg" = --fit-server-print ]; then
        [ "$FIT_MODE" != unsupported ] || exit 2
        printf 'CUDA0 373 48 79\n'
        exit 0
    fi
done
printf 'CUDA0 373 48 615\n'
`), 0700))
	const cardID = "pci:0000:02:00.0"
	cfg := config.GPUPlacement{ReserveMiB: 1024, Devices: map[string]map[string]string{"llama.cpp": {cardID: "CUDA0"}}}
	for _, tc := range []struct {
		mode string
		env  string
		want int
	}{
		{"supported", "", 631},
		{"legacy", "", 1167},
		{"unsupported", "", 1167},
		{"supported", "LLAMA_ARG_SPEC_TYPE=ngram-simple", 1167},
	} {
		t.Run(tc.mode+tc.env, func(t *testing.T) {
			model := config.ModelConfig{
				Proxy: "http://localhost:18100", Env: []string{"FIT_MODE=" + tc.mode},
				Placement: &config.ModelPlacement{Engine: "llama.cpp", FitExecutable: fit, Path: "chat.gguf", Context: 4096, Parallel: 1},
			}
			if tc.env != "" {
				model.Env = append(model.Env, tc.env)
			}
			var planner Planner
			propose := func(free int) *Launch {
				launch, err := planner.Propose(t.Context(), cfg, "chat", model, []Card{{ID: cardID, Free: free}}, nil)
				require.NoError(t, err)
				return launch
			}
			launch := propose(3000)
			require.NotNil(t, launch)
			require.Equal(t, tc.want, launch.Needs[cardID])
			require.Equal(t, tc.want < 1800-1024, propose(1800) != nil)
			require.Nil(t, propose(1500))
		})
	}
}

func TestPlacement_RecheckRAMBeforeEviction(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell")
	}
	dir := t.TempDir()
	python := filepath.Join(dir, "python")
	t.Setenv("PROBE_LOG", filepath.Join(dir, "calls"))
	require.NoError(t, os.WriteFile(python, []byte(`#!/bin/sh
echo called >> "$PROBE_LOG"
echo '{"needs":{"a":1},"argv":["x"],"evict":["idle"]}'
`), 0700))
	mc := config.ModelConfig{Proxy: "http://localhost:18100", Placement: &config.ModelPlacement{Engine: "llama.cpp", Python: python, Path: "/chat.gguf"}}
	var p Planner
	for range 2 {
		l, err := p.Propose(t.Context(), config.GPUPlacement{}, "chat", mc, []Card{{ID: "a", Total: 100, Free: 50}}, nil)
		require.NoError(t, err)
		require.NotNil(t, l)
	}
	calls, err := os.ReadFile(os.Getenv("PROBE_LOG"))
	require.NoError(t, err)
	require.Equal(t, "called\ncalled\n", string(calls))
}
