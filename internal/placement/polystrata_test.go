package placement

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/stretchr/testify/require"
)

func TestPlacement_PolyStrataMTP(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "run.json")
	server := filepath.Join(dir, "server.py")
	require.NoError(t, os.WriteFile(server, nil, 0600))
	const run = `{"gpu":[0,1],"args":["--max-context","16384","--mtp","mtp/rt","--spec","4"]}`
	require.NoError(t, os.WriteFile(profile, []byte(run), 0600))
	cfg := config.GPUPlacement{ReserveMiB: 1024, Devices: map[string]map[string]string{
		"polystrata": {"a": "3", "b": "1", "c": "0", "d": "2"},
	}}
	model := config.ModelConfig{Proxy: "http://127.0.0.1:18222", Placement: &config.ModelPlacement{
		Engine: "polystrata", Path: profile, Executable: server, Context: 16384, Parallel: 1, GPUCount: 2, VRAMMiB: 29000,
	}}
	cards := []Card{
		{ID: "a", Total: 30704, Free: 30024},
		{ID: "b", Total: 30704, Free: 30023},
		{ID: "c", Total: 30704, Free: 30704, Stale: true},
		{ID: "unmapped", Total: 40000, Free: 40000},
		{ID: "d", Total: 30704, Free: 20000},
	}
	var planner Planner
	launch, err := planner.Propose(t.Context(), cfg, "chat", model, cards, nil)
	require.NoError(t, err)
	require.Nil(t, launch)
	launch, err = planner.Propose(t.Context(), cfg, "chat", model, cards, []Resident{{Model: "idle", Needs: map[string]int{"d": 10500}}})
	require.NoError(t, err)
	require.NotNil(t, launch)
	require.Equal(t, []string{"idle"}, launch.Evict)
	require.Equal(t, map[string]int{"a": 29000, "d": 29000}, launch.Needs)
	require.Equal(t, []string{server, "--engine", "strata", "--config", profile, "--host", "127.0.0.1", "--port", "18222", "--gpu", "2,3", "--offline", "--idle-unload", "0"}, launch.Argv[1:])
	contents, err := os.ReadFile(profile)
	require.NoError(t, err)
	require.Equal(t, run, string(contents))
	for _, tc := range []struct{ profile, want string }{
		{`{"args":["--max-context","8192"]}`, "--max-context"},
		{`{"args":["--max-context","16384"]}`, "--mtp"},
		{`{"args":["--max-context","16384","--mtp","mtp/rt","--spec","1"]}`, "--spec"},
		{`{"args":["--max-context","16384"],"drafting":"off"}`, "disables MTP"},
		{`{"lazy_load":true}`, "overrides"},
		{`{"hip_ordinal":0}`, "overrides"},
		{`{"env":{"HIP_VISIBLE_DEVICES":"1"}}`, "overrides"},
	} {
		require.NoError(t, os.WriteFile(profile, []byte(tc.profile), 0600))
		_, err := planner.Propose(t.Context(), cfg, "chat", model, cards, nil)
		require.ErrorContains(t, err, tc.want)
	}
}

func TestPlacement_PolyStrataAdaptiveSplit(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "run.json")
	server := filepath.Join(dir, "server.py")
	require.NoError(t, os.WriteFile(server, nil, 0600))
	require.NoError(t, os.WriteFile(profile, []byte(`{"args":["--max-context","16384","--mtp","mtp/rt","--spec","4"]}`), 0600))
	cfg := config.GPUPlacement{ReserveMiB: 1024, Devices: map[string]map[string]string{
		"polystrata": {"a": "3", "b": "2", "c": "1", "d": "0"},
	}}
	model := config.ModelConfig{Proxy: "http://localhost:18100", Placement: &config.ModelPlacement{
		Engine: "polystrata", Path: profile, Executable: server, Context: 16384, Parallel: 1, GPUCount: 3, MinGPUCount: 2, VRAMMiB: 29000,
	}}
	cards := []Card{
		{ID: "a", Total: 30704, Free: 30700},
		{ID: "b", Total: 30704, Free: 30024},
		{ID: "c", Total: 30704, Free: 30023},
		{ID: "d", Total: 30704, Free: 30023},
	}
	var planner Planner
	check := func(devices string, idle []Resident, evict ...string) {
		t.Helper()
		l, err := planner.Propose(t.Context(), cfg, "chat", model, cards, idle)
		require.NoError(t, err)
		if devices == "" {
			require.Nil(t, l)
			return
		}
		require.NotNil(t, l)
		require.Contains(t, l.Argv, devices)
		require.ElementsMatch(t, evict, l.Evict)
		expected := map[string]int{}
		for id, ordinal := range cfg.Devices["polystrata"] {
			if strings.Contains(devices, ordinal) {
				expected[id] = 29000
			}
		}
		require.Equal(t, expected, l.Needs)
	}
	idle := []Resident{{Model: "cold", Needs: map[string]int{"c": 500}}}
	check("3,2", idle)
	cards[1].Free--
	check("", nil)
	check("3,1", idle, "cold")
	cards[1].Free++
	cards[2].Free = 30600
	check("3,1,2", nil)
	cards[3].Free = 30500
	check("3,1,0", nil)
	cards[0].Stale = true
	check("1,0,2", nil)
	model.Placement.MinGPUCount = 0
	cards[1].Free--
	check("", nil)

	model.Placement.GPUCount = 4
	model.Placement.MinGPUCount = 1
	cards[0].Stale = false
	cards[1].Free++
	check("3,1,0,2", nil)
	cards[1].Free--
	check("3,1,0", nil)
	cards[3].Free = 0
	check("3,1", nil)
	cards[2].Free = 30023
	check("3", idle)
	cards[0].Free = 0
	check("", nil)
	check("1", idle, "cold")
}

func TestPlacement_PolyStrataAutomatic(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "run.json")
	server := filepath.Join(dir, "server.py")
	for _, name := range []string{"server.py", "model.gguf", "draft.gguf", "dense.bin"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
	}
	require.NoError(t, os.Truncate(filepath.Join(dir, "model.gguf"), 26000<<20))
	require.NoError(t, os.Truncate(filepath.Join(dir, "draft.gguf"), 1000<<20))
	cfg := config.GPUPlacement{ReserveMiB: 1024, Devices: map[string]map[string]string{
		"polystrata": {"a": "3", "b": "2", "c": "1", "d": "0"},
	}}
	p := &config.ModelPlacement{Engine: "polystrata", Path: profile, Executable: server, Context: 16384, Parallel: 1}
	model := config.ModelConfig{Proxy: "http://localhost:18100", Placement: p}
	cards := []Card{
		{ID: "a", Total: 30704, Free: 30700},
		{ID: "b", Total: 30704, Free: 30000},
		{ID: "c", Total: 30704, Free: 30600},
		{ID: "d", Total: 30704, Free: 30704, Stale: true},
	}
	var planner Planner
	check := func(args, devices string) {
		t.Helper()
		run := fmt.Sprintf(`{"cwd":%q,"args":["--max-context","%d",%s]}`, dir, p.Context, args)
		require.NoError(t, os.WriteFile(profile, []byte(run), 0600))
		launch, err := planner.Propose(t.Context(), cfg, "chat", model, cards, nil)
		require.NoError(t, err)
		if devices == "" {
			require.Nil(t, launch)
			return
		}
		require.NotNil(t, launch)
		require.Contains(t, launch.Argv, devices)
		require.Len(t, launch.Needs, 1+strings.Count(devices, ","))
		for _, need := range launch.Needs {
			require.Equal(t, 28721, need)
		}
	}
	const gguf = `"--model","model.gguf","--draft-model","draft.gguf"`
	check(gguf, "3")
	p.Context = 131072
	check(gguf, "3,1")
	p.Context = 16384
	check(gguf+`,"--vram-reserve-mib","4096"`, "3,1")
	p.MinGPUCount = 3
	check(gguf, "3,1,2")
	cards[1].Free = 10000
	check(gguf, "")
	p.MinGPUCount = 0
	cards[1].Free = 30000
	require.NoError(t, os.WriteFile(filepath.Join(dir, "native_experts.txt"), []byte("# strata native experts v4: (n_expert 512, total 77017907200; absolute offsets)"), 0600))
	check(`"--pack","."`, "3,1,2")
	cards[3].Stale = false
	check(`"--pack","."`, "0,3,1")
	p.GPUCount = 4
	check(gguf, "0,3,1,2")
}

func TestPlacement_PolyStrataContextOverride(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "run.json")
	server := filepath.Join(dir, "server.py")
	const original = `{"args":["--max-context","16384","--model","model.gguf"]}`
	require.NoError(t, os.WriteFile(profile, []byte(original), 0400))
	require.NoError(t, os.WriteFile(server, []byte(`
import json,sys
from pathlib import Path
path=Path(sys.argv[sys.argv.index("--config")+1])
args=json.loads(path.read_text())["args"]
assert args==["--max-context","131072","--model","model.gguf"]
print(path)
`), 0600))
	cfg := config.GPUPlacement{Devices: map[string]map[string]string{"polystrata": {"a": "0"}}}
	m := config.ModelConfig{Proxy: "http://localhost:19121", Placement: &config.ModelPlacement{
		Engine: "polystrata", Path: profile, Executable: server, Context: 131072, OverrideContext: true, Parallel: 1, GPUCount: 1,
	}}
	var planner Planner
	launch, err := planner.Propose(t.Context(), cfg, "chat", m, []Card{{ID: "a", Free: 30704, Total: 30704}}, nil)
	require.NoError(t, err)
	require.NotNil(t, launch)
	cmd, cleanup, _, err := launch.WorkerCommand(t.Context(), nil)
	require.NoError(t, err)
	defer cleanup()
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	require.NoFileExists(t, strings.TrimSpace(string(output)))
	data, err := os.ReadFile(profile)
	require.NoError(t, err)
	require.Equal(t, original, string(data))
}

func TestPlacement_V620VerifyDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")
	cfg := config.GPUPlacement{Devices: map[string]map[string]string{"polystrata": {"a": "3", "b": "2", "c": "1"}}}
	model := config.ModelConfig{Proxy: "http://localhost:18100", Placement: &config.ModelPlacement{
		Engine: "polystrata", Path: path, Executable: path, Context: 131072, Parallel: 1, GPUCount: 3, VRAMMiB: 28000,
	}}
	cards := []Card{{ID: "a", Name: "AMD amdgpu 0x73a1", Free: 30000}, {ID: "b", Name: "AMD Radeon PRO V620", Free: 30000}, {ID: "c", Name: "AMD amdgpu 0x73a1", Free: 30000}}
	plan := func(backend, env string) map[string]string {
		t.Helper()
		run := fmt.Sprintf(`{"backend":"%s","env":%s,"args":["--pack","pack","--mtp","rt","--spec","4","--max-context","131072"]}`, backend, env)
		require.NoError(t, os.WriteFile(path, []byte(run), 0600))
		var planner Planner
		l, err := planner.Propose(t.Context(), cfg, "chat", model, cards, nil)
		require.NoError(t, err)
		require.NotNil(t, l)
		return l.Env
	}
	require.Equal(t, map[string]string{
		"STRATA_VERIFY_COHERENT": "1", "STRATA_DOORBELL_STORE": "1",
		"STRATA_VERIFY_ALL_RESIDENT": "0", "STRATA_VERIFY_TRACE": "1",
		"GPU_MAX_HW_QUEUES": "2", "HSA_ENABLE_SDMA": "0",
	}, plan("hip", "{}"))
	require.Empty(t, plan("cuda", "{}"))
	model.Placement.PolyStrataMTP = "off"
	off := plan("hip", "{}")
	require.Equal(t, "1", off["STRATA_VERIFY_COHERENT"])
	require.NotContains(t, off, "GPU_MAX_HW_QUEUES")
	require.NotContains(t, off, "HSA_ENABLE_SDMA")
	model.Placement.PolyStrataMTP = "on"
	model.Placement.GPUCount = 2
	enabled := plan("hip", "{}")
	require.Equal(t, "2", enabled["GPU_MAX_HW_QUEUES"])
	require.Equal(t, "0", enabled["HSA_ENABLE_SDMA"])
	model.Placement.GPUCount = 3
	model.Env = []string{"STRATA_VERIFY_TRACE=0", "GPU_MAX_HW_QUEUES=4"}
	got := plan("hip", `{"STRATA_VERIFY_ALL_RESIDENT":"1","HSA_ENABLE_SDMA":"1"}`)
	require.NotContains(t, got, "STRATA_VERIFY_ALL_RESIDENT")
	require.NotContains(t, got, "STRATA_VERIFY_TRACE")
	require.NotContains(t, got, "GPU_MAX_HW_QUEUES")
	require.NotContains(t, got, "HSA_ENABLE_SDMA")
	model.Env = nil
	cards[1].Name = "AMD MI300X"
	require.Empty(t, plan("hip", "{}"))
	cards[1].Name = "AMD Radeon PRO V620"
	model.Placement.GPUCount = 1
	require.Empty(t, plan("hip", "{}"))
}

func TestPlacement_ManagedPolyStrataLaunch(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "run.json")
	server := filepath.Join(dir, "server.py")
	const original = `{"fancylm_managed":true,"backend":"hip","args":["--max-context","131072","--pack","pack","--mtp","rt","--spec","4","--resident-budget-gib","40"]}`
	require.NoError(t, os.WriteFile(profile, []byte(original), 0400))
	require.NoError(t, os.WriteFile(server, []byte(`
import json,os,sys
from pathlib import Path
p=json.loads(Path(sys.argv[sys.argv.index("--config")+1]).read_text())
assert "fancylm_managed" not in p
assert "FANCYLM_RESIDENT_GIB" not in os.environ
a=p["args"]
assert a[a.index("--max-context")+1]=="196608"
assert a[a.index("--spec")+1]=="4"
assert 1<=int(a[a.index("--resident-budget-gib")+1])<=52
`), 0600))
	cfg := config.GPUPlacement{Devices: map[string]map[string]string{"polystrata": {"a": "3"}}}
	m := config.ModelConfig{Proxy: "http://localhost:19234", Placement: &config.ModelPlacement{Engine: "polystrata", Path: profile, Executable: server, Context: 196608, OverrideContext: true, Parallel: 1, GPUCount: 1}}
	var planner Planner
	launch, err := planner.Propose(t.Context(), cfg, "chat", m, []Card{{ID: "a", Free: 30686, Total: 30704}}, nil)
	require.NoError(t, err)
	require.NotNil(t, launch)
	cmd, cleanup, _, err := launch.WorkerCommand(t.Context(), nil)
	require.NoError(t, err)
	defer cleanup()
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	data, err := os.ReadFile(profile)
	require.NoError(t, err)
	require.Equal(t, original, string(data))
}

func TestPlacement_PolyStrataQwen4TwoSlots(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "run.json")
	server := filepath.Join(dir, "server.py")
	weights := filepath.Join(dir, "model-00001-of-00002.gguf")
	ple := filepath.Join(dir, "engram.gguf")
	file, err := os.Create(weights)
	require.NoError(t, err)
	write := func(value any) { require.NoError(t, binary.Write(file, binary.LittleEndian, value)) }
	str := func(s string) {
		write(uint64(len(s)))
		_, err := file.WriteString(s)
		require.NoError(t, err)
	}
	_, err = file.WriteString("GGUF")
	require.NoError(t, err)
	write(uint32(3))
	write(uint64(0))
	write(uint64(4))
	str("general.architecture")
	write(uint32(8))
	str("qwen4exp")
	for _, field := range []struct {
		key   string
		value uint32
	}{{"block_count", 41}, {"embedding_length", 2048}, {"expert_count", 256}} {
		str("qwen4exp." + field.key)
		write(uint32(4))
		write(field.value)
	}
	require.NoError(t, file.Close())
	require.NoError(t, os.WriteFile(ple, []byte("table"), 0600))
	const source = `{"cwd":%q,"args":["--model","model-00001-of-00002.gguf","--ple-gguf","engram.gguf","--max-context","65536","--kv","q8_0","--kv-whole","--no-draft","--vram-reserve-mib","4096"]}`
	original := fmt.Sprintf(source, dir)
	require.NoError(t, os.WriteFile(profile, []byte(original), 0600))
	require.NoError(t, os.WriteFile(server, []byte(`
import json, sys
from pathlib import Path
p = json.loads(Path(sys.argv[sys.argv.index("--config")+1]).read_text())
assert p["parallel"] == 2
assert p["drafting"] == "off"
args = p["args"]
assert args[args.index("--vram-reserve-mib")+1] == "6000"
assert sys.argv[sys.argv.index("--gpu")+1] == "0"
`), 0600))

	cfg := config.GPUPlacement{ReserveMiB: 1024, Devices: map[string]map[string]string{"polystrata": {"a": "0", "b": "1"}}}
	p := &config.ModelPlacement{Engine: "polystrata", Path: profile, Executable: server, Parallel: 2,
		Context: 65536, OverrideContext: true, GPUCount: 1, VRAMMiB: 10000}
	model := config.ModelConfig{Proxy: "http://localhost:19234", Placement: p}
	cards := []Card{{ID: "a", Free: 16000, Total: 16000}, {ID: "b", Free: 16000, Total: 16000}}
	plan := func() (*Launch, error) {
		var planner Planner
		return planner.Propose(t.Context(), cfg, "qwen4", model, cards, nil)
	}
	launch, err := plan()
	require.NoError(t, err)
	require.NotNil(t, launch)
	require.Equal(t, map[string]int{"a": 10000}, launch.Needs)
	require.Equal(t, map[string]int{"a": 15216}, launch.MinFreeMiB)
	cmd, cleanup, _, err := launch.WorkerCommand(t.Context(), nil)
	require.NoError(t, err)
	defer cleanup()
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	data, err := os.ReadFile(profile)
	require.NoError(t, err)
	require.Equal(t, original, string(data))

	cards[0].Free = 14000
	launch, err = plan()
	require.NoError(t, err)
	require.NotNil(t, launch)
	require.Equal(t, map[string]int{"b": 15216}, launch.MinFreeMiB)
	cards[0].Free = 16000

	p.Context = 131072
	launch, err = plan()
	require.NoError(t, err)
	require.Nil(t, launch, "two cards and host offload cannot supply one card's resident KV")
	p.Context = 65536

	withBatchFlag := strings.Replace(original, `"--no-draft"`, `"--no-draft","--batch","1"`, 1)
	require.NoError(t, os.WriteFile(profile, []byte(withBatchFlag), 0600))
	_, err = plan()
	require.ErrorContains(t, err, "placement.parallel")
	require.NoError(t, os.WriteFile(profile, []byte(original), 0600))

	require.NoError(t, os.Remove(ple))
	_, err = plan()
	require.ErrorContains(t, err, "external PLE table")
}

func TestPlacement_PolyStrataExternalPLEWithDraftDirectory(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "run.json")
	server := filepath.Join(dir, "server.py")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "draft"), 0700))
	for _, path := range []string{"trunk.gguf", "engram.gguf", "draft/model.safetensors", "server.py"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, path), []byte("fixture"), 0600))
	}
	const source = `{"cwd":%q,"args":["--model","trunk.gguf","--ple-gguf","engram.gguf","--max-context","4096","--draft-model","draft","--batch","1"]}`
	require.NoError(t, os.WriteFile(profile, []byte(fmt.Sprintf(source, dir)), 0600))

	cfg := config.GPUPlacement{ReserveMiB: 1024, Devices: map[string]map[string]string{"polystrata": {"a": "0"}}}
	model := config.ModelConfig{Proxy: "http://localhost:19234", Placement: &config.ModelPlacement{
		Engine: "polystrata", Path: profile, Executable: server, Parallel: 1, Context: 4096,
	}}
	var planner Planner
	launch, err := planner.Propose(t.Context(), cfg, "qwen4", model, []Card{{ID: "a", Free: 16000, Total: 16000}}, nil)
	require.NoError(t, err)
	require.NotNil(t, launch)
}

func TestPlacement_XolotlPack(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(data), 0600))
		return p
	}
	write("ds4.txt", "format gguf\nmodel_dir "+dir+"\n")
	write("tensors.txt", "file 0 data.gguf\nt layers.1.engram.embed.weight IQ4_NL 0 0 1073741824 256\nt norm.weight F32 0 1073741824 1024 256\n")
	shard := write("data.gguf", "")
	require.NoError(t, os.Truncate(shard, (1<<30)+1024))
	profile := write("profile.json", fmt.Sprintf(`{"arch":"deepseek41","args":["--pack",%q,"--max-context","4096","--reserve-mib","32"]}`, dir))
	model := config.ModelConfig{Proxy: "http://localhost:18100", Placement: &config.ModelPlacement{Engine: "xolotl", Executable: write("server.py", ""), Path: profile, Parallel: 1, Context: 4096}}
	cfg := config.GPUPlacement{Devices: map[string]map[string]string{"xolotl": {"a": "3", "b": "2"}}}
	cards := []Card{{ID: "a", Total: 1024, Free: 1024}, {ID: "b", Total: 1024, Free: 1024}}
	var planner Planner
	launch, err := planner.Propose(t.Context(), cfg, "chat", model, cards, nil)
	require.NoError(t, err)
	require.NotNil(t, launch)
	require.Len(t, launch.Needs, 1)
	require.Equal(t, "xolotl", launch.Engine)
	require.Contains(t, strings.Join(launch.Argv, " "), "--engine xolotl")
	model.Placement.GPUCount = 2
	require.NoError(t, os.Truncate(shard, 1024))
	_, err = planner.Propose(t.Context(), cfg, "chat", model, cards, nil)
	require.ErrorContains(t, err, "exceeds shard")
	require.NoError(t, os.Remove(shard))
	_, err = planner.Propose(t.Context(), cfg, "chat", model, cards, nil)
	require.ErrorContains(t, err, "missing or empty Xolotl shard")
}
