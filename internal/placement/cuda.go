package placement

import (
	"context"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/perf"
)

// MeasureCUDAStartup attributes GPU memory to the worker's processes at readiness.
func (l *Launch) MeasureCUDAStartup(ctx context.Context, pid int, container string) {
	if len(l.CUDACards) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pids := []string{strconv.Itoa(pid)}
	args := []string{"nvidia-smi", "--query-compute-apps=pid,gpu_bus_id,used_gpu_memory", "--format=csv,noheader,nounits"}
	if container != "" {
		// NVML reports PIDs in the caller's namespace. A sibling router cannot
		// see the worker's CUDA processes through its own nvidia-smi.
		args = append([]string{"docker", "exec", container, l.docker.python, "-c", `
import os, sys
print(" ".join(pid for pid in os.listdir("/proc") if pid.isdecimal()), flush=True)
os.execvp(sys.argv[1], sys.argv[1:])
`}, args...)
	}
	out, err := exec.CommandContext(ctx, args[0], args[1:]...).Output()
	if err != nil {
		return
	}
	output := string(out)
	if container != "" {
		line, rest, _ := strings.Cut(output, "\n")
		pids, output = strings.Fields(line), rest
	}
	if usage := cudaProcessMemory(output, pids, l.CUDACards); len(usage) > 0 {
		l.cudaStartupVRAM.Store(&usage)
	}
}

func (l *Launch) CUDAStartupVRAM() map[string]int {
	if vram := l.cudaStartupVRAM.Load(); vram != nil {
		return *vram
	}
	return nil
}

func cudaProcessMemory(output string, pids, cards []string) map[string]int {
	usage := map[string]int{}
	for line := range strings.SplitSeq(output, "\n") {
		pid, rest, ok := strings.Cut(line, ",")
		if !ok || !slices.Contains(pids, strings.TrimSpace(pid)) {
			continue
		}
		bus, value, ok := strings.Cut(rest, ",")
		card := "pci:" + perf.NormalizePCIAddress(bus)
		mib, err := strconv.Atoi(strings.TrimSpace(value))
		if ok && err == nil && mib > 0 && slices.Contains(cards, card) {
			usage[card] += mib
		}
	}
	return usage
}
