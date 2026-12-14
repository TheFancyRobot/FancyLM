package placement

import (
	"context"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/perf"
	"github.com/shirou/gopsutil/v4/process"
)

// MeasureCUDAStartup attributes GPU memory to the worker's processes at readiness.
func (l *Launch) MeasureCUDAStartup(ctx context.Context, pid int, container string) {
	if len(l.CUDACards) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	args := []string{"nvidia-smi", "--query-compute-apps=pid,gpu_bus_id,used_gpu_memory", "--format=csv,noheader,nounits"}
	if container != "" {
		// Query within the worker for drivers that filter processes by PID namespace.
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
	var usage map[string]int
	if container != "" {
		line, rows, _ := strings.Cut(output, "\n")
		top, err := exec.CommandContext(ctx, "docker", "top", container, "-eo", "pid").Output()
		if err != nil {
			return
		}
		usage = cudaContainerMemory(rows, string(top), line, l.CUDACards)
	} else {
		usage = cudaProcessMemory(output, cudaNativePIDs(ctx, output, pid), l.CUDACards)
	}
	if len(usage) > 0 {
		l.cudaStartupVRAM.Store(&usage)
	}
}

func (l *Launch) CUDAStartupVRAM() map[string]int {
	if vram := l.cudaStartupVRAM.Load(); vram != nil {
		return *vram
	}
	return nil
}

func cudaContainerMemory(rows, dockerTop, namespacePIDs string, cards []string) map[string]int {
	hostPIDs := strings.Fields(dockerTop)
	if len(hostPIDs) < 2 || hostPIDs[0] != "PID" {
		return nil
	}
	// Older drivers report host PIDs even from inside a container.
	if usage := cudaProcessMemory(rows, hostPIDs[1:], cards); len(usage) > 0 {
		return usage
	}

	// Require a scoped process list before accepting namespace PID matches.
	localPIDs := strings.Fields(namespacePIDs)
	for line := range strings.SplitSeq(rows, "\n") {
		pid, _, ok := strings.Cut(line, ",")
		pid = strings.TrimSpace(pid)
		if ok && (slices.Contains(hostPIDs[1:], pid) || !slices.Contains(localPIDs, pid)) {
			return nil
		}
	}
	return cudaProcessMemory(rows, localPIDs, cards)
}

func cudaNativePIDs(ctx context.Context, output string, root int) []string {
	pids := []string{strconv.Itoa(root)}
	for line := range strings.SplitSeq(output, "\n") {
		pid, _, ok := strings.Cut(line, ",")
		pid = strings.TrimSpace(pid)
		if !ok || slices.Contains(pids, pid) {
			continue
		}
		id, err := strconv.ParseInt(pid, 10, 32)
		if err != nil {
			continue
		}
		// Walk the ancestors of each reported GPU process rather than scanning
		// the system process table for every child of a native wrapper.
		if cudaWorkerDescendant(int32(id), int32(root), func(id int32) (int32, error) {
			p, err := process.NewProcessWithContext(ctx, id)
			if err != nil {
				return 0, err
			}
			return p.PpidWithContext(ctx)
		}) {
			pids = append(pids, pid)
		}
	}
	return pids
}

func cudaWorkerDescendant(pid, root int32, parent func(int32) (int32, error)) bool {
	for pid > 1 {
		if pid == root {
			return true
		}
		ppid, err := parent(pid)
		if err != nil || ppid == pid {
			return false
		}
		pid = ppid
	}
	return false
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
