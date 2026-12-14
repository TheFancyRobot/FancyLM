// Package polystrata manages optional, isolated PolyStrata installations.
package polystrata

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	Image    = "python@sha256:7a8b475003c4fe15a2cd4e55e5cfc2f3560bdc9333d624f24cdd6d4340fd7a17"
	Root     = "/opt/strata"
	Version  = "0.1.73 / 2bf0c4a"
	Source   = Root + "/weights/" + Filename
	Filename = "Qwen3.8-Flash-Next-UD-Q4_K_XL-00001-of-00004.gguf"
)

//go:embed setup.py
var setup string

var digests = map[string]string{
	"hip-rx6000":  "c1f8a2871c185d1dec88277ce48fff89ec87e4d2e2157b3b2a9acf93a73d679e",
	"hip-rx7900":  "710a34c254cd4e0e27b00650b4e54617ab3787726b68f5ac8f85af8c14e7b7ef",
	"hip-rx9070":  "845192cb9234cdaec65449daa37a48cb52b50ef92862e47a73f1167d86d9e1b8",
	"cuda-cuda12": "cd273b6d354f6e0cc96fe71fde543b5b18e484b7e407b964c2151d6b76de9676",
	"cuda-cuda13": "cb26b74a4e62b0f820e600e3dad0d30d33bb69f8de0f2ad3916f9c882cee41a2",
}

func Hardware(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "v620"), strings.Contains(n, "0x73a1"), strings.Contains(n, "gfx1030"), strings.Contains(n, "rx 68"), strings.Contains(n, "rx 69"):
		return "hip-rx6000"
	case strings.Contains(n, "rx 7900"), strings.Contains(n, "gfx1100"), strings.Contains(n, "0x744c"):
		return "hip-rx7900"
	case strings.Contains(n, "rx 9070"), strings.Contains(n, "gfx1201"), strings.Contains(n, "0x7550"):
		return "hip-rx9070"
	case strings.Contains(n, "rtx 50"), strings.Contains(n, "blackwell"):
		return "cuda-cuda13"
	case strings.Contains(n, "nvidia"), strings.Contains(n, "geforce"), strings.Contains(n, "rtx "):
		return "cuda-cuda12"
	}
	return ""
}

type Runtime struct {
	Volume   string            `json:"volume"`
	Version  string            `json:"version"`
	Variant  string            `json:"variant"`
	Bindings map[string]string `json:"bindings,omitempty"`
}

type Model struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Key    string `json:"key"`
}

type Files struct {
	Shards   int  `json:"shards"`
	Draft    bool `json:"draft"`
	Prepared bool `json:"prepared"`
}

func Candidate(id, path string) Model {
	return Model{id, path, fmt.Sprintf("%x", sha256.Sum256([]byte(id+"\x00"+path)))}
}

func Environment() []string {
	return []string{"PYTHONPATH=" + Root + "/packages", "LD_LIBRARY_PATH=" + Root + "/engine", "PYTHONDONTWRITEBYTECODE=1"}
}

func (r Runtime) Mount() string { return r.Volume + ":" + Root + ":ro" }

func (r Runtime) Remove(ctx context.Context) error {
	if !strings.HasPrefix(r.Volume, "fancylm-strata-") {
		return fmt.Errorf("invalid managed volume")
	}
	out, err := exec.CommandContext(ctx, "docker", "volume", "inspect", "--format", `{{index .Labels "io.fancylm.polystrata"}}`, r.Volume).Output()
	if err != nil || strings.TrimSpace(string(out)) != "managed" {
		return fmt.Errorf("cannot verify managed volume ownership")
	}
	return exec.CommandContext(ctx, "docker", "volume", "rm", r.Volume).Run()
}

func Install(ctx context.Context, variant string, previous *Runtime, report func(string)) (*Runtime, error) {
	if digests[variant] == "" {
		return nil, fmt.Errorf("unsupported accelerator")
	}
	r := &Runtime{Volume: "fancylm-strata-" + strings.ToLower(rand.Text()), Variant: variant, Version: Version}
	report("Creating an isolated Docker volume")
	if err := exec.CommandContext(ctx, "docker", "volume", "create", "--label", "io.fancylm.polystrata=managed", r.Volume).Run(); err != nil {
		return nil, fmt.Errorf("cannot create a Docker volume")
	}
	var mounts []string
	if previous != nil {
		r.Bindings = previous.Bindings
		mounts = []string{previous.Volume + ":/previous:ro"}
	}
	report("Starting the pinned Python container")
	if _, err := r.Run(ctx, "install", nil, mounts, report); err != nil {
		r.Cleanup()
		return nil, err
	}
	return r, nil
}

func (r Runtime) Cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = r.Remove(ctx)
}

func (r Runtime) Run(ctx context.Context, action string, models []Model, mounts []string, report func(string)) (map[string]Files, error) {
	name := "fancylm-setup-" + strings.ToLower(rand.Text())
	mount := r.Volume + ":" + Root
	args := []string{"run", "--rm", "-i", "--name", name, "--cpus", "2", "--security-opt", "no-new-privileges"}
	if action == "inspect" {
		mount += ":ro"
		args = append(args, "--network", "none", "--pull=never")
	}
	args = append(args, "-v", mount)
	for _, m := range slices.Compact(slices.Sorted(slices.Values(mounts))) {
		if !strings.HasSuffix(m, ":ro") {
			return nil, fmt.Errorf("model mounts must be read-only")
		}
		args = append(args, "-v", m)
	}
	for _, v := range Environment() {
		args = append(args, "-e", v)
	}
	cmd := exec.CommandContext(ctx, "docker", append(args, Image, "python3", "-c", setup)...)
	data, _ := json.Marshal(map[string]any{"action": action, "variant": r.Variant, "digest": digests[r.Variant], "models": models})
	cmd.Stdin = bytes.NewReader(data)
	stream, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("cannot start Docker setup")
	}
	last := "starting the setup container"
	var result map[string]Files
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "stage ") {
			last = strings.TrimPrefix(line, "stage ")
			report(last)
		}
		if action == "inspect" {
			err = json.Unmarshal(scanner.Bytes(), &result)
		}
	}
	if scanner.Err() != nil {
		_ = stream.Close()
	}
	if runErr := cmd.Wait(); runErr != nil || err != nil || scanner.Err() != nil {
		if ctx.Err() != nil {
			clean, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = exec.CommandContext(clean, "docker", "rm", "-f", name).Run()
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("setup failed during %s. Check Docker access, disk space, downloads and model files", last)
	}
	return result, nil
}

// Only reuse a catalog mount covering the GGUF, never a host path supplied by an HTTP client.
func SourceMount(source string, volumes []string) string {
	if filepath.Base(source) != Filename || !filepath.IsAbs(source) {
		return ""
	}
	best, depth := "", 0
	for _, v := range volumes {
		parts := strings.Split(v, ":")
		if len(parts) < 2 || !filepath.IsAbs(parts[1]) {
			continue
		}
		dir := filepath.Clean(parts[1])
		if dir == "/" || dir == Root || strings.HasPrefix(dir, Root+"/") {
			continue
		}
		if strings.HasPrefix(filepath.Clean(source), dir+"/") && len(dir) > depth {
			best, depth = parts[0]+":"+dir+":ro", len(dir)
		}
	}
	return best
}
