package placement

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/stretchr/testify/require"
)

func TestPlacement_AutomaticBackendAndPin(t *testing.T) {
	hip := config.DockerEngine{Devices: []string{"/dev/kfd"}}
	cuda := config.DockerEngine{GPUs: "all"}
	cfg := config.GPUPlacement{Docker: map[string]config.DockerEngine{"llama.cpp": cuda}}
	p := Planner{Engines: map[string]config.NamedEngine{
		"amd":          {Type: "llama.cpp", DockerEngine: hip},
		"experimental": {Type: "ik_llama.cpp", DockerEngine: cuda},
		"other":        {Type: "vllm", DockerEngine: cuda},
	}}
	m := &config.ModelPlacement{Engine: "polystrata", GGUF: "/qwen.gguf", ManagedDocker: &hip}
	amd := []Card{{Name: "AMD amdgpu 0x73a1"}, {Name: "NVIDIA", Stale: true}}
	nv := []Card{{Name: "NVIDIA RTX 2000 Ada Generation"}}
	require.Equal(t, []string{"polystrata", "amd"}, p.candidates(cfg, m, amd))
	require.Equal(t, []string{"llama.cpp"}, p.candidates(cfg, m, nv))
	m.ManagedDocker = &cuda
	require.Equal(t, []string{"llama.cpp", "polystrata"}, p.candidates(cfg, m, nv))
	p.Override = "experimental"
	require.Equal(t, []string{"experimental"}, p.candidates(cfg, m, nv))
	p.Override = ""
	m.GGUF = ""
	require.Equal(t, []string{"polystrata"}, p.candidates(cfg, m, nv))
}

func TestPlacement_AutoFallbackUsesOriginalSource(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX fixture")
	}
	dir := t.TempDir()
	fit := filepath.Join(dir, "llama-fit-params")
	require.NoError(t, os.WriteFile(fit, []byte(`#!/bin/sh
[ "$1" = "-m" ] && [ "$2" = "/src.gguf" ] && [ "$SOURCE" = original ] || exit 1
echo 'CUDA0 100 40 10'
`), 0700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := config.GPUPlacement{Devices: map[string]map[string]string{"llama.cpp": {"a": "CUDA0"}}}
	m := config.ModelConfig{Proxy: "http://localhost:1234", Env: []string{"SOURCE=poly"}, Placement: &config.ModelPlacement{
		Engine: "polystrata", Path: "/missing.json", Executable: "/missing.py", GGUF: "/src.gguf", GGUFEnv: []string{"SOURCE=original"}, Context: 131072, Parallel: 1,
	}}
	p := Planner{}
	cards := []Card{{ID: "a", Name: "AMD", Free: 4000}}
	l, err := p.Propose(t.Context(), cfg, "q", m, cards, nil)
	require.NoError(t, err)
	require.NotNil(t, l)
	require.Equal(t, "llama.cpp", l.Engine)
	require.Contains(t, l.Argv, "/src.gguf")
	require.Equal(t, []string{"SOURCE=original"}, l.engineEnv)
	require.Equal(t, "polystrata", m.Placement.Engine)
	p.Override = "polystrata"
	_, err = p.Propose(t.Context(), cfg, "q", m, cards, nil)
	require.ErrorContains(t, err, "server.py")
}

func TestPlacement_DraftAdapters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX fixture")
	}
	dir := t.TempDir()
	fit := filepath.Join(dir, "fit")
	require.NoError(t, os.WriteFile(fit, []byte(`#!/bin/sh
if [ "$1" = "--help" ]; then echo 'draft-mtp'; else echo 'CUDA2 120 30 40'; fi
`), 0700))
	profile := config.ModelPlacement{Engine: "llama.cpp", Path: "/main.gguf", Executable: fit, FitExecutable: fit, Context: 131072, Parallel: 1, MTP: "on", DraftModel: fit}
	run := func(ik bool) Launch {
		t.Helper()
		input, err := json.Marshal(map[string]any{"name": "chat", "model": profile, "port": 18100, "ik": ik, "margin": 256, "mapping": map[string]string{"a": "CUDA2"}, "cards": []Card{{ID: "a", Free: 6000, Total: 6100}}})
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), "python3", "-c", adapter)
		cmd.Stdin = bytes.NewReader(input)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		var l Launch
		require.NoError(t, json.Unmarshal(out, &l))
		return l
	}
	llama := run(false)
	require.Contains(t, llama.Argv, "draft-mtp")
	require.Contains(t, llama.Argv, "--spec-draft-device")
	require.Greater(t, llama.Needs["a"], 512)
	ik := run(true)
	require.Equal(t, "2", ik.Env["CUDA_VISIBLE_DEVICES"])
	require.Contains(t, ik.Argv, "mtp:n_max=4")
	require.Contains(t, ik.Argv, "--swa-compress")
	require.NotContains(t, ik.Argv, "--fit")
	require.Equal(t, 5744, ik.Needs["a"])
	profile.MTP = "off"
	require.NotContains(t, run(false).Argv, "draft-mtp")
	require.NotContains(t, run(true).Argv, "-md")
	t.Setenv("CUDA_VISIBLE_DEVICES", "5,1,3")
	require.Equal(t, "3", run(true).Env["CUDA_VISIBLE_DEVICES"])
	t.Setenv("CUDA_VISIBLE_DEVICES", "GPU-cafe,GPU-beef,GPU-babe")
	require.Equal(t, "GPU-babe", run(true).Env["CUDA_VISIBLE_DEVICES"])
}

func TestPlacement_OpenVINOCandidates(t *testing.T) {
	p := Planner{Engines: map[string]config.NamedEngine{"intel": {Type: "openvino"}}}
	cfg := config.GPUPlacement{}
	m := &config.ModelPlacement{Engine: "llama.cpp", Auto: true}
	cards := []Card{{Name: "NVIDIA"}}
	require.Equal(t, []string{"llama.cpp"}, p.candidates(cfg, m, cards))
	m.OpenVINOPath = "/model/openvino_language_model.xml"
	require.Equal(t, []string{"llama.cpp", "intel"}, p.candidates(cfg, m, cards))
	require.Equal(t, []string{"intel"}, p.candidates(cfg, m, nil))
	require.Equal(t, []string{"intel"}, p.candidates(cfg, m, []Card{{Stale: true}}))
	p.Override = "llama.cpp"
	require.Equal(t, []string{"llama.cpp"}, p.candidates(cfg, m, nil))
	p.Override = "intel"
	require.Equal(t, []string{"intel"}, p.candidates(cfg, m, cards))
	p.Override = "auto"
	m.CPUOnly = true
	m.Engine = "intel"
	require.Equal(t, []string{"intel"}, p.candidates(cfg, m, cards))
}

func TestPlacement_CheckpointShards(t *testing.T) {
	const checks = `
import tempfile
with tempfile.TemporaryDirectory() as tmp:
    first="chat-00001-of-00004.gguf"
    profile={"cwd":tmp,"args":["--model",first,"--shard","chat-00002-of-00004.gguf"]}
    for n in range(1,5):
        with (Path(tmp)/f"chat-{n:05d}-of-00004.gguf").open("wb") as f:
            f.truncate(n*MIB)
    assert polystrata_size_mib(profile,16384)==522
    (Path(tmp)/"chat-00003-of-00004.gguf").unlink()
    try:
        polystrata_size_mib(profile,16384)
    except ValueError as exc:
        assert "missing or empty GGUF shard" in str(exc)
    else:
        raise AssertionError("incomplete split checkpoint admitted")
`
	out, err := exec.CommandContext(t.Context(), "python3", "-c", "__name__='test'\n"+adapter+checks).CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestPlacement_PolyStrataReserveDuringEviction(t *testing.T) {
	checks := `
import tempfile
with tempfile.TemporaryDirectory() as tmp:
    server=Path(tmp)/"server.py"; server.touch()
    profile=Path(tmp)/"run.json"; profile.write_text(json.dumps({"args":["--max-context","16384","--model","model.gguf","--vram-reserve-mib","4096"]}))
    available_ram_mib=lambda:0
    polystrata_size_mib=lambda *args:28000
    req=dict(model=dict(engine="polystrata",context=16384,executable=str(server),path=str(profile)),mapping={"a":"0"},cards=[dict(id="a",name="GPU",totalMiB=32768,freeMiB=31744,stale=False)],margin=1024,port=18222,name="test",idle=[dict(model="idle",needs={"a":1024})])
    assert propose(req)["evict"]==["idle"]
`
	out, err := exec.CommandContext(t.Context(), "python3", "-c", "__name__='test'\n"+adapter+checks).CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestPlacement_XolotlDirectGGUF(t *testing.T) {
	const checks = `
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    server = root / "server.py"
    server.write_text("import json,sys; print(open(sys.argv[sys.argv.index('--config')+1]).read())")
    packer = root / "tools/dsv41/pack_gguf.py"
    packer.parent.mkdir(parents=True)
    packer.write_text("""
from pathlib import Path
import sys
pack=Path(sys.argv[sys.argv.index('--out')+1])
pack.mkdir()
assert sys.argv[-2:] == ['ds-00001-of-00002.gguf', 'ds-00002-of-00002.gguf']
(pack/'ds4.txt').write_text('format gguf\\nmodel_dir '+sys.argv[2]+'\\n')
(pack/'tensors.txt').write_text('file 0 '+sys.argv[-1]+'\\nt norm.weight F32 0 0 4 1\\n')
""")
    template = root / "fancylm.json"
    template.write_text(json.dumps(dict(arch="deepseek41", args=["--max-context","512","--pack","old"])))
    XOLOTL_PACK = XOLOTL_PACK.replace("/xolotl/",tmp+"/")
    first = root / "ds-00001-of-00002.gguf"
    first.write_bytes(b'TEST')
    req = dict(model=dict(engine="xolotl",context=4096,executable=str(server),path=str(first),gpuCount=1),
               mapping={"a":"2"},cards=[dict(id="a",name="GPU",totalMiB=32768,freeMiB=31744,stale=False)],
               margin=1024,port=18222,name="test")
    try:
        propose(req)
    except ValueError as exc:
        assert "missing or empty GGUF shard" in str(exc)
    else:
        raise AssertionError("missing shard admitted")
    (root/"ds-00002-of-00002.gguf").write_bytes(b'TEST')
    launch = propose(req)
    assert launch["argv"][-4:] == ["2", "--offline", "--idle-unload", "0"]
    profile = json.loads(subprocess.check_output(launch["argv"], env=dict(os.environ, TMPDIR=tmp)))
    assert profile["model_name"] == "test" and profile["args"][1] == "4096"
    assert Path(profile["tokenizer"]).parent == Path(profile["args"][3])
    assert (Path(profile["args"][3]) / "ds4.txt").is_file()
    assert json.loads(template.read_text())["args"][1] == "512"
`
	out, err := exec.CommandContext(t.Context(), "python3", "-c", "__name__='test'\n"+adapter+checks).CombinedOutput()
	require.NoError(t, err, string(out))
}
