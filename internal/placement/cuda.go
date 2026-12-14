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
	var usage map[string]int
	if container != "" {
		usage = l.cudaDockerMemory(ctx, container, args)
	} else {
		out, err := exec.CommandContext(ctx, args[0], args[1:]...).Output()
		if err != nil {
			return
		}
		rows := cudaProcesses(string(out))
		usage = cudaProcessMemory(rows, cudaNativePIDs(ctx, rows, pid), l.CUDACards)
	}
	if len(usage) > 0 {
		l.cudaStartupVRAM.Store(&usage)
	}
}

func (l *Launch) cudaDockerMemory(ctx context.Context, container string, args []string) map[string]int {
	// Query within the worker for drivers that filter processes by PID namespace.
	worker := append([]string{"docker", "exec", container, l.docker.python, "-c", `
import os, sys
print(" ".join(pid for pid in os.listdir("/proc") if pid.isdecimal()), flush=True)
os.execvp(sys.argv[1], sys.argv[1:])
`}, args...)
	out, err := exec.CommandContext(ctx, worker[0], worker[1:]...).Output()
	if err != nil {
		return nil
	}
	line, output, _ := strings.Cut(string(out), "\n")
	rows := cudaProcesses(output)
	if len(rows) == 0 {
		return nil
	}
	top, err := exec.CommandContext(ctx, "docker", "top", container, "-eo", "pid").Output()
	if err != nil {
		return nil
	}
	hostPIDs := strings.Fields(string(top))
	if len(hostPIDs) < 2 || hostPIDs[0] != "PID" {
		return nil
	}
	localPIDs := strings.Fields(line)
	if cudaHostScope(rows, hostPIDs[1:], localPIDs) {
		return cudaProcessMemory(rows, hostPIDs[1:], l.CUDACards)
	}
	if slices.ContainsFunc(rows, func(row cudaProcess) bool { return !slices.Contains(localPIDs, row.pid) }) {
		return nil
	}

	// A colliding host PID would also appear in the router's GPU query. Compare
	// only GPUs visible to both and require the worker PID to survive the check.
	devices, err := exec.CommandContext(ctx, args[0], "--query-gpu=pci.bus_id", "--format=csv,noheader").Output()
	if err != nil {
		return nil
	}
	reference, err := exec.CommandContext(ctx, args[0], args[1:]...).Output()
	if err != nil {
		return nil
	}
	confirmed, err := exec.CommandContext(ctx, worker[0], worker[1:]...).Output()
	if err != nil {
		return nil
	}
	line, output, _ = strings.Cut(string(confirmed), "\n")
	visible := strings.Fields(string(devices))
	for i := range visible {
		visible[i] = "pci:" + perf.NormalizePCIAddress(visible[i])
	}
	return cudaNamespaceMemory(rows, cudaProcesses(output), cudaProcesses(string(reference)), strings.Fields(line), visible, l.CUDACards)
}

func (l *Launch) CUDAStartupVRAM() map[string]int {
	if vram := l.cudaStartupVRAM.Load(); vram != nil {
		return *vram
	}
	return nil
}

func cudaHostScope(rows []cudaProcess, hostPIDs, localPIDs []string) bool {
	allHost := len(rows) > 0
	for _, row := range rows {
		host := slices.Contains(hostPIDs, row.pid)
		if host && !slices.Contains(localPIDs, row.pid) {
			return true
		}
		allHost = allHost && host
	}
	// If all rows belong to the worker's host list, either scope gives the
	// same measurement. A partial match may be a namespace PID collision.
	return allHost
}

func cudaNamespaceMemory(initial, confirmed, reference []cudaProcess, localPIDs, visible, cards []string) map[string]int {
	usage := map[string]int{}
	for _, row := range confirmed {
		matches := func(other cudaProcess) bool { return row.pid == other.pid && row.card == other.card }
		if row.mib > 0 && slices.Contains(cards, row.card) && slices.Contains(visible, row.card) &&
			slices.Contains(localPIDs, row.pid) && slices.ContainsFunc(initial, matches) && !slices.ContainsFunc(reference, matches) {
			usage[row.card] += row.mib
		}
	}
	return usage
}

func cudaNativePIDs(ctx context.Context, rows []cudaProcess, root int) []string {
	pids := []string{strconv.Itoa(root)}
	for _, row := range rows {
		if slices.Contains(pids, row.pid) {
			continue
		}
		id, err := strconv.ParseInt(row.pid, 10, 32)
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
			pids = append(pids, row.pid)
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

type cudaProcess struct {
	pid, card string
	mib       int
}

func cudaProcesses(output string) []cudaProcess {
	var rows []cudaProcess
	for line := range strings.SplitSeq(output, "\n") {
		pid, rest, ok := strings.Cut(line, ",")
		if !ok {
			continue
		}
		bus, value, ok := strings.Cut(rest, ",")
		if ok {
			mib, _ := strconv.Atoi(strings.TrimSpace(value))
			rows = append(rows, cudaProcess{strings.TrimSpace(pid), "pci:" + perf.NormalizePCIAddress(bus), mib})
		}
	}
	return rows
}

func cudaProcessMemory(rows []cudaProcess, pids, cards []string) map[string]int {
	usage := map[string]int{}
	for _, row := range rows {
		if row.mib > 0 && slices.Contains(pids, row.pid) && slices.Contains(cards, row.card) {
			usage[row.card] += row.mib
		}
	}
	return usage
}
