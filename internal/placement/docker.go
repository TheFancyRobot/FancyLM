package placement

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
)

//go:embed docker_child.py
var dockerChild string

type dockerRuntime struct {
	engine config.DockerEngine
	parent string
	image  string
	python string
	model  string
}

func resolveDockerRuntime(ctx context.Context, engine config.DockerEngine, python, model string) (*dockerRuntime, error) {
	parent := os.Getenv("FANCYLM_CONTAINER_NAME")
	if parent == "" {
		var err error
		parent, err = os.Hostname()
		if err != nil {
			return nil, err
		}
	}
	// Pin both identities through the cold start even if a tag or name is reassigned.
	inspect := func(kind, name string) (string, error) {
		out, err := exec.CommandContext(ctx, "docker", kind, "inspect", "--format", "{{.Id}}", "--", name).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("inspecting Docker %s %q: %w: %s", kind, name, err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	parent, err := inspect("container", parent)
	if err != nil {
		return nil, err
	}
	image, err := inspect("image", engine.Image)
	if err != nil {
		return nil, err
	}
	return &dockerRuntime{engine: engine, parent: parent, image: image, python: python, model: model}, nil
}

// command keeps the attach stream open for the lifetime of the engine. A router
// that dies before sending the frame cannot start an unattended worker.
func (d *dockerRuntime) command(ctx context.Context, role string, argv, env []string, input []byte, memoryMiB int) (*exec.Cmd, func(), string, error) {
	name := "fancylm-" + role + "-" + strings.ToLower(rand.Text())
	args := []string{"run", "--rm", "--pull=never", "--interactive", "--init", "--no-healthcheck", "--name", name,
		"--label", "io.fancylm.router=" + d.parent, "--label", "io.fancylm.model=" + d.model, "--label", "io.fancylm.role=" + role,
		"--network", "container:" + d.parent}
	if memoryMiB > 0 {
		limit := fmt.Sprintf("%dm", memoryMiB)
		args = append(args, "--memory", limit, "--memory-swap", limit)
	}
	for _, v := range d.engine.Volumes {
		args = append(args, "--volume", v)
	}
	for _, device := range d.engine.Devices {
		args = append(args, "--device", device)
	}
	if d.engine.GPUs != "" {
		args = append(args, "--gpus", d.engine.GPUs)
	}
	args = append(args, "--entrypoint", d.python, "--", d.image, "-c", dockerChild)
	cmd := exec.CommandContext(ctx, "docker", append(args, argv...)...)
	frame, err := json.Marshal(struct {
		Env   []string `json:"env"`
		Input string   `json:"input"`
	}{env, string(input)})
	if err != nil {
		return nil, nil, "", err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, "", err
	}
	cmd.Stdin = reader
	go func() {
		_, _ = writer.Write(append(frame, '\n'))
	}()
	return cmd, func() {
		_ = reader.Close()
		_ = writer.Close()
		// A failed or cancelled attach can leave a created container behind.
		// This name belongs to exactly one launch, including across retries.
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(cleanup, "docker", "rm", "--force", name).Run()
	}, name, nil
}
