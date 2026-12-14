package router

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/perf"
	"github.com/TheFancyRobot/FancyLM/internal/placement"
	"github.com/TheFancyRobot/FancyLM/internal/process"
	"github.com/TheFancyRobot/FancyLM/internal/swaputil"
)

type idleEviction struct {
	id   string
	done chan bool
}

type ModelRuntime struct {
	DefaultEngine  string         `json:"defaultEngine,omitempty"`
	EngineOverride string         `json:"engineOverride,omitempty"`
	EngineOptions  []string       `json:"engineOptions,omitempty"`
	LabelOverride  string         `json:"labelOverride,omitempty"`
	ModelPath      string         `json:"path,omitempty"`
	DefaultLabel   string         `json:"defaultLabel,omitempty"`
	State          string         `json:"state"`
	Engine         string         `json:"engine,omitempty"`
	Cards          map[string]int `json:"cards,omitempty"`
	StartupVRAMMiB map[string]int `json:"startupVramMiB,omitempty"`
	Seconds        int            `json:"seconds"`
	Source         string         `json:"source"`
	Active         int64          `json:"active"`
	ExpiresAt      *time.Time     `json:"expiresAt,omitempty"`
	Waiting        string         `json:"waiting,omitempty"`
}

// Shared by group, matrix and capacity routers. Only concrete local workers
// are eligible for automatic teardown.
func (b *baseRouter) SetPerformance(p *perf.Controller) { b.performance.Store(p) }
func (b *baseRouter) SetIdleTimeout(id string, seconds int) {
	if p, ok := b.processes[id].(*process.ProcessCommand); ok {
		p.SetIdleTimeout(seconds)
	}
}

func (b *baseRouter) SetEngineOverride(id, name string) {
	if name == "" {
		b.engineOverrides.Delete(id)
	} else {
		b.engineOverrides.Store(id, name)
	}
}

func (b *baseRouter) engineOverride(id string) string {
	value, _ := b.engineOverrides.Load(id)
	name, _ := value.(string)
	return name
}

func (b *baseRouter) tryEvict(id string, expired bool) bool {
	p, ok := b.processes[id].(*process.ProcessCommand)
	if !ok || p.State() != process.StateReady || !b.schedule.Idle(id) {
		return false
	}
	ttl, last, n := p.Idle()
	if n != 0 || (expired && (ttl <= 0 || time.Since(last) < time.Duration(ttl)*time.Second)) {
		return false
	}
	return p.Stop(b.unloadTimeout(id)) == nil
}
func (b *baseRouter) unloadExpired() {
	for id := range b.processes {
		b.tryEvict(id, true)
	}
}

func (b *baseRouter) ModelRuntime(id string) ModelRuntime {
	p, ok := b.processes[id].(*process.ProcessCommand)
	if !ok {
		return ModelRuntime{}
	}
	ttl, last, active := p.Idle()
	state := p.State()
	r := ModelRuntime{State: string(state), Seconds: ttl, Active: active, Waiting: p.WaitReason()}
	if cfg := b.config.Models[id].Placement; cfg != nil {
		r.Engine = cfg.Engine
		if options := b.config.EngineOptions(id); len(options) > 0 {
			r.EngineOptions = options
			r.DefaultEngine = cfg.Engine
			r.EngineOverride = b.engineOverride(id)
			if r.EngineOverride != "" {
				r.Engine = r.EngineOverride
			}
		}
		r.ModelPath = cfg.Path
	}
	if launch := p.Launch(); launch != nil && (state == process.StateStarting || state == process.StateReady || state == process.StateStopping) {
		r.Cards = launch.Needs
		r.StartupVRAMMiB = launch.CUDAStartupVRAM()
		if launch.Engine != "" {
			r.Engine = launch.Engine
		}
	}
	if state == process.StateReady && active == 0 && ttl > 0 {
		deadline := last.Add(time.Duration(ttl) * time.Second)
		r.ExpiresAt = &deadline
	}
	return r
}

func (b *baseRouter) GPUCards(ctx context.Context) []placement.Card {
	sim := b.config.GPUPlacement.SimulatedGPUs
	if len(sim) > 0 {
		cards := make([]placement.Card, len(sim))
		for i, size := range sim {
			id := fmt.Sprintf("sim:%d", i)
			free := size
			for _, proc := range b.processes {
				p, ok := proc.(*process.ProcessCommand)
				if ok && (p.State() == process.StateStarting || p.State() == process.StateReady || p.State() == process.StateStopping) {
					if l := p.Launch(); l != nil {
						free -= l.Needs[id]
					}
				}
			}
			cards[i] = placement.Card{ID: id, Name: "Simulated GPU", Index: i, Free: max(0, free), Total: size, Sampled: time.Now()}
		}
		return cards
	}
	if p := b.performance.Load(); p != nil {
		freshness := max(15*time.Second, 3*b.config.Performance.Every)
		m, err := p.GPUMemorySnapshot(ctx, freshness)
		if err == nil {
			return placement.Inventory(m, freshness)
		}
	}
	return []placement.Card{}
}

func (b *baseRouter) idleResidents(target string) []placement.Resident {
	var residents []placement.Resident
	for id, proc := range b.processes {
		p, ok := proc.(*process.ProcessCommand)
		if !ok || id == target || p.State() != process.StateReady {
			continue
		}
		_, last, n := p.Idle()
		l := p.Launch()
		if n == 0 && l != nil {
			residents = append(residents, placement.Resident{Model: id, Needs: l.Needs, LastUse: last})
		}
	}
	sort.Slice(residents, func(i, j int) bool {
		if residents[i].LastUse.Equal(residents[j].LastUse) {
			return residents[i].Model < residents[j].Model
		}
		return residents[i].LastUse.Before(residents[j].LastUse)
	})
	return residents
}

func (b *baseRouter) startPlaced(ctx context.Context, id string, startup time.Duration) error {
	p := b.processes[id].(*process.ProcessCommand)
	waitCtx := ctx
	if seconds := b.config.GPUPlacement.WaitSeconds; seconds > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
		defer cancel()
	}
	reason := "Waiting for placement"
	p.SetWaitReason(reason)
	defer p.SetWaitReason("")
	// A setting change cannot mix probes from one image with a worker from another.
	model := b.config.Models[id]
	if name := b.engineOverride(id); name != "" {
		profile := *model.Placement
		profile.Engine = name
		model.Placement = &profile
	}
	planner := placement.Planner{Engines: b.config.Engines}
	sharedPlanner := placement.Planner{Engines: b.config.Engines}
	for {
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("%w for %s: %s (%w)", swaputil.ErrPlacementUnavailable, id, reason, waitCtx.Err())
		case b.startGPU <- struct{}{}:
		}
		started, detail, err := b.attemptPlacement(ctx, waitCtx, id, model, p, startup, &planner, &sharedPlanner)
		<-b.startGPU
		if err != nil || started {
			return err
		}
		reason = detail
		p.SetWaitReason(reason)
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("%w for %s: %s (%w)", swaputil.ErrPlacementUnavailable, id, reason, waitCtx.Err())
		case <-time.After(350 * time.Millisecond):
		}
	}
}

// Serialize cold starts through readiness, then require a post-load reading.
// Already running models serve concurrently. A capacity wait releases the gate.
func (b *baseRouter) attemptPlacement(ctx, waitCtx context.Context, id string, model config.ModelConfig, p *process.ProcessCommand, startup time.Duration, planner, sharedPlanner *placement.Planner) (bool, string, error) {
	if p.State() == process.StateReady {
		return true, "", nil
	}
	cards := b.GPUCards(waitCtx)
	fresh := false
	for i := range cards {
		if !cards[i].Sampled.After(b.gpuFreshAfter) {
			cards[i].Stale = true
		}
		fresh = fresh || !cards[i].Stale
	}
	if !fresh {
		return false, "Waiting for fresh GPU memory readings", nil
	}
	cfg := b.config.GPUPlacement
	local := b.idleResidents(id)
	l, err := planner.Propose(waitCtx, cfg, id, model, cards, local)
	foreign := make(map[string]string)
	if l == nil && err == nil && cfg.IdleWorkerURL != "" {
		workers, ownerErr := placement.IdleWorkers(waitCtx, cfg.IdleWorkerURL)
		if ownerErr != nil {
			return false, "Waiting for idle worker inventory: " + ownerErr.Error(), nil
		}
		for _, worker := range workers {
			token := worker.Model
			key := "external:" + token
			if token == "" || len(worker.Needs) == 0 || b.Handles(key) {
				continue
			}
			foreign[key] = token
			worker.Model = key
			local = append(local, worker)
		}
		if len(foreign) > 0 {
			l, err = sharedPlanner.Propose(waitCtx, cfg, id, model, cards, local)
		}
	}
	if err != nil {
		if waitCtx.Err() != nil {
			return false, "", fmt.Errorf("%w: %w", swaputil.ErrPlacementUnavailable, err)
		}
		return false, "", err
	}
	if l == nil {
		return false, "Insufficient free VRAM for this model and context", nil
	}
	if len(l.Evict) > 0 {
		for _, victim := range l.Evict {
			if token, ok := foreign[victim]; ok {
				stopped, err := placement.EvictIdleWorker(waitCtx, cfg.IdleWorkerURL, token)
				if err != nil {
					return false, "Waiting for idle worker release: " + err.Error(), nil
				}
				if !stopped {
					return false, "Idle worker changed during placement", nil
				}
				b.gpuFreshAfter = time.Now()
				continue
			}
			req := idleEviction{id: victim, done: make(chan bool, 1)}
			select {
			case b.idleCh <- req:
			case <-waitCtx.Done():
				return false, "", waitCtx.Err()
			}
			select {
			case stopped := <-req.done:
				if !stopped {
					return false, "Idle worker changed during placement", nil
				}
				b.gpuFreshAfter = time.Now()
			case <-waitCtx.Done():
				return false, "", waitCtx.Err()
			}
		}
		return false, "Waiting for idle workers to release VRAM", nil
	}
	// A real fit probe can take several seconds. An external workload may have
	// claimed the observed memory while the probe was running.
	remaining := make(map[string]int)
	for _, card := range b.GPUCards(waitCtx) {
		if !card.Stale && card.Sampled.After(b.gpuFreshAfter) {
			remaining[card.ID] = card.Free - b.config.GPUPlacement.ReserveMiB
		}
	}
	for card, need := range l.Needs {
		if remaining[card] < need {
			return false, "GPU memory changed during placement", nil
		}
	}
	if err := waitCtx.Err(); err != nil {
		return false, "", fmt.Errorf("%w: %w", swaputil.ErrPlacementUnavailable, err)
	}
	p.SetLaunch(l)
	p.SetWaitReason("")
	b.logger.Infof("placing %s on GPUs (estimated MiB): %v", id, l.Needs)
	err = p.EnsureReady(ctx, startup)
	if err != nil && ctx.Err() != nil {
		// EnsureReady can return on cancellation while the process is starting.
		// Join teardown before a different worker can claim the same memory.
		p.Stop(b.unloadTimeout(id))
	}
	if err != nil {
		p.SetLaunch(nil)
	}
	b.gpuFreshAfter = time.Now()
	return true, "", err
}
