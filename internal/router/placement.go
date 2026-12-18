package router

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/perf"
	"github.com/TheFancyRobot/FancyLM/internal/placement"
	"github.com/TheFancyRobot/FancyLM/internal/process"
	"github.com/TheFancyRobot/FancyLM/internal/swaputil"
)

type idleEviction struct {
	ctx     context.Context
	target  string
	victims []placement.Resident
	done    chan bool
}

type ModelRuntime struct {
	Hybrid             *placement.HybridPlan   `json:"hybrid,omitempty"`
	SplitEngine        string                  `json:"splitEngine,omitempty"`
	PolyStrataDefault  *config.PolyStrataSplit `json:"polystrataDefault,omitempty"`
	PolyStrataOverride *config.PolyStrataSplit `json:"polystrataOverride,omitempty"`
	DefaultEngine      string                  `json:"defaultEngine,omitempty"`
	EngineOverride     string                  `json:"engineOverride,omitempty"`
	Automatic          bool                    `json:"automatic,omitempty"`
	EngineOptions      []string                `json:"engineOptions,omitempty"`
	LabelOverride      string                  `json:"labelOverride,omitempty"`
	ModelPath          string                  `json:"path,omitempty"`
	DefaultLabel       string                  `json:"defaultLabel,omitempty"`
	State              string                  `json:"state"`
	Engine             string                  `json:"engine,omitempty"`
	Cards              map[string]int          `json:"cards,omitempty"`
	StartupVRAMMiB     map[string]int          `json:"startupVramMiB,omitempty"`
	Seconds            int                     `json:"seconds"`
	Source             string                  `json:"source"`
	Active             int64                   `json:"active"`
	ExpiresAt          *time.Time              `json:"expiresAt,omitempty"`
	Waiting            string                  `json:"waiting,omitempty"`
}

// Shared by group, matrix and capacity routers. Only concrete local workers
// are eligible for automatic teardown.
func (b *baseRouter) SetPerformance(p *perf.Controller) {
	// Called before the first admission. The shared monitor can still
	// contain samples captured while the previous server owned the GPUs.
	b.gpuFreshAfter = time.Now()
	b.performance.Store(p)
}
func (b *baseRouter) SetIdleTimeout(id string, seconds int) {
	if p, ok := b.processes[id].(*process.ProcessCommand); ok {
		p.SetIdleTimeout(seconds)
	}
}

func (b *baseRouter) SetPolyStrataOverride(id string, split *config.PolyStrataSplit) {
	if split == nil {
		b.polyStrataOverrides.Delete(id)
	} else {
		b.polyStrataOverrides.Store(id, *split)
	}
}

func (b *baseRouter) polyStrataOverride(id string) *config.PolyStrataSplit {
	if value, ok := b.polyStrataOverrides.Load(id); ok {
		split := value.(config.PolyStrataSplit)
		return &split
	}
	return nil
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
	if r.Waiting != "" {
		if position := b.gpuQueue.position(id); position > 0 {
			r.Waiting = fmt.Sprintf("GPU queue #%d · %s", position, r.Waiting)
		}
	}
	if cfg := b.config.Models[id].Placement; cfg != nil {
		r.Engine = cfg.Engine
		r.Automatic = cfg.Auto || cfg.GGUF != "" || cfg.Engine == "llama.cpp"
		r.SplitEngine = b.config.SplitEngine(id)
		if r.SplitEngine != "" {
			split := cfg.Split()
			r.PolyStrataDefault = &split
			r.PolyStrataOverride = b.polyStrataOverride(id)
		}
		if options := b.config.EngineOptions(id); len(options) > 0 {
			r.EngineOptions = options
			if r.Automatic && !slices.Contains(options, cfg.Engine) {
				r.EngineOptions = append([]string{cfg.Engine}, options...)
			}
			if !r.Automatic && b.config.AllowsEngine(id, "auto") {
				r.EngineOptions = append([]string{"auto"}, options...)
			}
			r.DefaultEngine = cfg.Engine
			r.EngineOverride = b.engineOverride(id)
			if r.EngineOverride != "" && r.EngineOverride != "auto" {
				r.Engine = r.EngineOverride
			}
		}
		r.ModelPath = cfg.Path
	}
	if launch := p.Launch(); launch != nil && (state == process.StateStarting || state == process.StateReady || state == process.StateStopping) {
		r.Hybrid = launch.Hybrid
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

// A serving process may release and recreate its engine internally. A
// temporarily high free reading must not invalidate any part of its launch.
func (b *baseRouter) placementCards(ctx context.Context) []placement.Card {
	cards := b.GPUCards(ctx)
	launches := map[string]*placement.Launch{}
	for id, proc := range b.processes {
		if p, ok := proc.(*process.ProcessCommand); ok {
			if l := p.Launch(); l != nil {
				launches[id] = l
			}
		}
	}
	reserveLaunches(cards, launches)
	return cards
}

func reserveLaunches(cards []placement.Card, launches map[string]*placement.Launch) {
	for i := range cards {
		card := &cards[i]
		external := 0
		card.Reserved = 0
		for id, l := range launches {
			need := l.Needs[card.ID]
			card.Reserved += need
			external = max(external, l.ExternalMiB[card.ID])
			if need > 0 && config.IsStrata(l.Engine) && len(l.Needs) > 1 {
				card.HeldBy = id
			}
		}
		card.Free = max(0, min(card.Free, card.Total-card.Reserved-external))
	}
}

// Take this snapshot on the event loop. A handler may already be admitted
// even though it has not entered the process's HTTP handler yet.
func (b *baseRouter) idleResidents() []placement.Resident {
	var residents []placement.Resident
	for id, proc := range b.processes {
		p, ok := proc.(*process.ProcessCommand)
		if !ok || p.State() != process.StateReady || !b.schedule.Idle(id) {
			continue
		}
		_, last, n := p.Idle()
		if l := p.Launch(); n == 0 && l != nil {
			residents = append(residents, placement.Resident{Model: id, Needs: l.Needs, LastUse: last})
		}
	}
	// Stabilize equal-size ties and the planner's miss cache.
	slices.SortFunc(residents, func(a, b placement.Resident) int {
		if order := a.LastUse.Compare(b.LastUse); order != 0 {
			return order
		}
		return strings.Compare(a.Model, b.Model)
	})
	return residents
}

// Revalidate the entire local plan before the first stop. No new grants
// can enter between this check and teardown on the router's event loop.
func (b *baseRouter) reclaimIdle(req idleEviction) bool {
	for _, v := range req.victims {
		p, ok := b.processes[v.Model].(*process.ProcessCommand)
		if !ok || p.State() != process.StateReady || !b.schedule.Idle(v.Model) {
			return false
		}
		_, _, n := p.Idle()
		launch := p.Launch()
		if n != 0 || launch == nil || !maps.Equal(launch.Needs, v.Needs) {
			return false
		}
	}
	for _, v := range req.victims {
		if req.ctx.Err() != nil || !b.tryEvict(v.Model, false) {
			return false
		}
		b.logger.Infof("released idle worker %s for %s (all GPUs, estimated MiB): %v", v.Model, req.target, v.Needs)
	}
	return true
}

func (b *baseRouter) startPlaced(ctx context.Context, id string, startup time.Duration, ticket *placementTicket) error {
	p := b.processes[id].(*process.ProcessCommand)
	waitCtx := ctx
	if seconds := b.config.GPUPlacement.WaitSeconds; seconds > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
		defer cancel()
	}
	reason := "Queued for GPU placement"
	p.SetWaitReason(reason)
	defer p.SetWaitReason("")
	// A setting change cannot mix probes from one image with a worker from another.
	model := b.config.Models[id]
	if b.config.SplitEngine(id) != "" {
		if split := b.polyStrataOverride(id); split != nil {
			profile := *model.Placement
			profile.GPUCount, profile.MinGPUCount, profile.VRAMMiB = split.GPUCount, split.MinGPUCount, split.VRAMMiB
			model.Placement = &profile
		}
	}
	override := b.engineOverride(id)
	planner := placement.Planner{Engines: b.config.Engines, Override: override}
	sharedPlanner := placement.Planner{Engines: b.config.Engines, Override: override}
	for {
		if err := ticket.wait(waitCtx); err != nil {
			return fmt.Errorf("%w for %s: %s (%w)", swaputil.ErrPlacementUnavailable, id, reason, err)
		}
		for {
			started, detail, err := b.attemptPlacement(ctx, waitCtx, id, model, p, startup, &planner, &sharedPlanner)
			if err != nil || started {
				return err
			}
			// Replan after a committed eviction before passing the turn.
			if detail == "" {
				continue
			}
			reason = detail
			p.SetWaitReason(reason)
			break
		}
		b.gpuQueue.yield(ticket)
	}
}

// Serialize cold starts through readiness, then require a post-load reading.
// Already running models serve concurrently. A capacity wait releases the gate.
func (b *baseRouter) attemptPlacement(ctx, waitCtx context.Context, id string, model config.ModelConfig, p *process.ProcessCommand, startup time.Duration, planner, sharedPlanner *placement.Planner) (bool, string, error) {
	if p.State() == process.StateReady {
		return true, "", nil
	}
	cards := b.placementCards(waitCtx)
	fresh := false
	for i := range cards {
		if !cards[i].Sampled.After(b.gpuFreshAfter) {
			cards[i].Stale = true
		}
		fresh = fresh || !cards[i].Stale
	}
	canCPU := model.Placement.OpenVINOPath != "" && (planner.Override == "" || planner.Override == "auto" || b.config.Engines[planner.Override].Type == "openvino")
	if !fresh && !canCPU {
		return false, "Waiting for fresh GPU memory readings", nil
	}
	cfg := b.config.GPUPlacement
	reply := make(chan []placement.Resident, 1)
	select {
	case b.inventoryCh <- reply:
	case <-waitCtx.Done():
		return false, "", fmt.Errorf("%w: %w", swaputil.ErrPlacementUnavailable, waitCtx.Err())
	}
	local := <-reply
	l, err := planner.Propose(waitCtx, cfg, id, model, cards, local)
	foreign := make(map[string]string)
	if err == nil && fresh && !model.Placement.CPUOnly && cfg.IdleWorkerURL != "" && (l == nil || len(l.Evict) > 0) {
		workers, ownerErr := placement.IdleWorkers(waitCtx, cfg.IdleWorkerURL)
		if ownerErr != nil && l == nil {
			return false, "Waiting for idle worker inventory: " + ownerErr.Error(), nil
		}
		for _, worker := range workers {
			token := worker.Model
			key := "external:" + token
			if token == "" || len(worker.Needs) == 0 || b.Handles(key) || foreign[key] != "" {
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
		if canCPU {
			return false, "Waiting for available host memory or a GPU fit", nil
		}
		if model.Placement.GGUF != "" && (planner.Override == "" || planner.Override == "auto") {
			return false, "Waiting for a compatible engine to fit available GPU and host memory", nil
		}
		if splitEngine := b.config.SplitEngine(id); splitEngine != "" && (planner.Override == splitEngine || planner.Override == "" && model.Placement.Engine == splitEngine) {
			engine := "PolyStrata"
			if splitEngine == "xolotl" {
				engine = "Xolotl"
			}
			return false, "Waiting for enough GPUs and available memory for " + engine, nil
		}
		if b.config.SupportsHybrid(id) && model.Placement.Hybrid != "gpu" {
			return false, "Waiting for a llama.cpp fit within GPU and host memory limits", nil
		}
		return false, "Insufficient free VRAM for this model and context", nil
	}
	if len(l.Evict) > 0 {
		var victims []placement.Resident
		for _, victim := range l.Evict {
			if token, ok := foreign[victim]; ok {
				// Respect the size ordering across owners. Replan after each
				// local batch or conditional remote release.
				if len(victims) > 0 {
					break
				}
				stopped, err := placement.EvictIdleWorker(waitCtx, cfg.IdleWorkerURL, token)
				if err != nil {
					return false, "Waiting for idle worker release: " + err.Error(), nil
				}
				if !stopped {
					return false, "Idle worker changed during placement", nil
				}
				return b.afterReclaim(waitCtx, p, l.Needs)
			}
			index := slices.IndexFunc(local, func(v placement.Resident) bool { return v.Model == victim })
			if index < 0 {
				return false, "Idle worker changed during placement", nil
			}
			victims = append(victims, local[index])
		}
		req := idleEviction{ctx: waitCtx, target: id, victims: victims, done: make(chan bool, 1)}
		select {
		case b.idleCh <- req:
		case <-waitCtx.Done():
			return false, "", fmt.Errorf("%w: %w", swaputil.ErrPlacementUnavailable, waitCtx.Err())
		}
		stopped := <-req.done
		if !stopped {
			b.gpuFreshAfter = time.Now()
			return false, "Idle worker changed during placement", nil
		}
		return b.afterReclaim(waitCtx, p, l.Needs)
	}
	// A real fit probe can take several seconds. An external workload may have
	// claimed the observed memory while the probe was running.
	var verifiedCards []placement.Card
	if len(l.MinFreeMiB) > 0 {
		const reason = "Waiting for GPU memory readings after the fit probe"
		p.SetWaitReason(reason)
		verifiedCards, err = b.waitForGPUCards(waitCtx, time.Now(), l.MinFreeMiB, b.placementCards)
		if err != nil {
			return false, "", err
		}
		if verifiedCards == nil {
			return false, reason, nil
		}
	} else {
		verifiedCards = b.placementCards(waitCtx)
	}
	remaining := make(map[string]int)
	l.ExternalMiB = make(map[string]int)
	for _, card := range verifiedCards {
		// Preserve unrelated allocations observed before this worker started,
		// even while the engine temporarily releases its own GPU buffers.
		if l.Needs[card.ID] > 0 {
			l.ExternalMiB[card.ID] = max(0, card.Total-card.Free-card.Reserved)
		}
		if card.HeldBy == "" && !card.Stale && card.Sampled.After(b.gpuFreshAfter) {
			remaining[card.ID] = card.Free
		}
	}
	for card, need := range l.Needs {
		if remaining[card] < max(need+b.config.GPUPlacement.ReserveMiB, l.MinFreeMiB[card]) {
			return false, "GPU memory changed during placement", nil
		}
	}
	if err := waitCtx.Err(); err != nil {
		return false, "", fmt.Errorf("%w: %w", swaputil.ErrPlacementUnavailable, err)
	}
	p.SetLaunch(l)
	p.SetWaitReason("")
	if len(l.Needs) == 0 {
		b.logger.Infof("placing %s with %s on CPU", id, l.Engine)
	} else {
		b.logger.Infof("placing %s with %s on GPUs (estimated MiB): %v", id, l.Engine, l.Needs)
	}
	err = p.EnsureReady(ctx, startup)
	if err != nil && ctx.Err() != nil {
		// EnsureReady can return on cancellation while the process is starting.
		// Join teardown before a different worker can claim the same memory.
		p.Stop(b.unloadTimeout(id))
	}
	if err != nil {
		p.SetLaunch(nil)
	}
	if len(l.Needs) > 0 {
		b.gpuFreshAfter = time.Now()
	}
	return true, "", err
}

// A release is for this particular request. Wait for a new reading of each
// intended card before replanning. Bound the turn if a monitor goes offline.
func (b *baseRouter) afterReclaim(ctx context.Context, p *process.ProcessCommand, needs map[string]int) (bool, string, error) {
	b.gpuFreshAfter = time.Now()
	const reason = "Waiting for fresh GPU memory readings after unload"
	p.SetWaitReason(reason)
	cards, err := b.waitForGPUCards(ctx, b.gpuFreshAfter, needs, b.GPUCards)
	if err != nil {
		return false, "", err
	}
	if cards == nil {
		return false, reason, nil
	}
	return false, "", nil
}

func (b *baseRouter) waitForGPUCards(ctx context.Context, after time.Time, needs map[string]int, sample func(context.Context) []placement.Card) ([]placement.Card, error) {
	limit := time.NewTimer(max(15*time.Second, 3*b.config.Performance.Every))
	defer limit.Stop()
	poll := time.NewTicker(350 * time.Millisecond)
	defer poll.Stop()
	for {
		fresh := 0
		cards := sample(ctx)
		for _, card := range cards {
			if needs[card.ID] > 0 && !card.Stale && card.Sampled.After(after) {
				fresh++
			}
		}
		if fresh == len(needs) {
			return cards, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", swaputil.ErrPlacementUnavailable, ctx.Err())
		case <-limit.C:
			return nil, nil
		case <-poll.C:
		}
	}
}
