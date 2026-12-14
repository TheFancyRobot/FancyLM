package server

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/polystrata"
)

type setupModel struct {
	polystrata.Model
	polystrata.Files
	Enabled  bool   `json:"enabled"`
	Download bool   `json:"download"`
	Mount    string `json:"-"`
}

func (s *Server) setupModels(r *polystrata.Runtime) []setupModel {
	models := []setupModel{}
	download := config.PolyStrataDownload
	id := download.ID()
	for name := range s.cfg.Models {
		if name == id {
			continue
		}
		model, mount := s.cfg.PolyStrataSource(name)
		if mount != "" && model.Source != "" {
			models = append(models, setupModel{Model: model, Mount: mount})
		}
	}
	rbindings := map[string]string{}
	if r != nil {
		rbindings = r.Bindings
	}
	for name, path := range rbindings {
		if name == id {
			continue
		}
		_, mount := s.cfg.PolyStrataSource(name)
		models = slices.DeleteFunc(models, func(m setupModel) bool { return m.Name == name })
		models = append(models, setupModel{Model: polystrata.Candidate(name, path), Mount: mount, Enabled: true})
	}
	slices.SortFunc(models, func(a, b setupModel) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return append(models, setupModel{Model: polystrata.Candidate(id, download.Path), Enabled: rbindings[id] != "", Download: true})
}

func inspectSetup(ctx context.Context, r *polystrata.Runtime, models []setupModel) error {
	// Engines may bind different host paths at the same destination.
	// Inspect each group in its own container to preserve source identity.
	groups := make(map[string][]int)
	for i, m := range models {
		groups[m.Mount] = append(groups[m.Mount], i)
	}
	for mount, indices := range groups {
		var inputs []polystrata.Model
		var mounts []string
		if mount != "" {
			mounts = []string{mount}
		}
		for _, i := range indices {
			inputs = append(inputs, models[i].Model)
		}
		files, err := r.Run(ctx, "inspect", inputs, mounts, func(string) {})
		if err != nil {
			return err
		}
		for _, i := range indices {
			models[i].Files = files[models[i].Key]
		}
	}
	return nil
}

func (s *Server) handlePolyStrata(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var req struct {
		Action string `json:"action"`
		Model  string `json:"model"`
	}
	write := func(data any) { w.Header().Set("Content-Type", "application/json"); json.NewEncoder(w).Encode(data) }
	if r.Method == http.MethodPost {
		if !s.authorizeSetup(w, r) {
			return
		}
		if !decodeSettings(w, r, &req) {
			return
		}
		if req.Action == "cancel" {
			s.engineJob.status(true)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if s.EditLibrary == nil {
			http.Error(w, "Catalog editing unavailable", http.StatusServiceUnavailable)
			return
		}
		if !s.scanMu.TryLock() {
			http.Error(w, "A setup or catalog change is in progress", http.StatusConflict)
			return
		}
		defer s.scanMu.Unlock()
		if _, _, busy := s.engineJob.status(false); busy || s.shuttingDown.Load() {
			http.Error(w, "Setup is busy. Refresh and retry", http.StatusConflict)
			return
		}
		switch req.Action {
		case "install", "update", "prepare", "enable", "disable", "remove":
		default:
			http.Error(w, "Unknown setup action", http.StatusBadRequest)
			return
		}
		s.polyStrataAction(ctx, w, req.Action, req.Model)
		return
	}
	stage, failure, busy := s.engineJob.status(false)
	reply := map[string]any{"busy": busy, "stage": stage, "failure": failure, "keyRequired": s.ModelEditorKey != "", "available": polystrata.Version}
	if busy {
		write(reply)
		return
	}
	lib, err := s.store.ModelLibrary(ctx)
	if err != nil {
		http.Error(w, "Cannot read model library", http.StatusInternalServerError)
		return
	}
	installed := lib.PolyStrata
	cards, variant, issue := s.setupHardware(ctx)
	models := s.setupModels(installed)
	reply["cards"], reply["variant"], reply["issue"] = cards, variant, issue
	if installed != nil && installed.Volume != "" {
		reply["installed"] = installed.Version
		reply["variant"] = installed.Variant
		if err := inspectSetup(ctx, installed, models); err != nil {
			reply["inspectionError"] = err.Error()
		}
	}
	reply["models"] = models
	reply["running"] = len(s.local.RunningModels())
	write(reply)
}

func (s *Server) setupHardware(ctx context.Context) ([]string, string, string) {
	names := []string{}
	variant := ""
	for _, card := range s.local.GPUCards(ctx) {
		if card.Stale {
			continue
		}
		names = append(names, card.Name)
		v := polystrata.Hardware(card.Name)
		if v == "" || (variant != "" && v != variant) {
			return names, "", "Automatic setup requires matching supported AMD or NVIDIA cards."
		}
		variant = v
	}
	if variant == "" {
		return names, "", "Waiting for compatible GPU telemetry. Check GPU monitoring."
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || exec.CommandContext(ctx, "docker", "container", "inspect", "--format", "{{.Id}}", routerContainer()).Run() != nil {
		return names, "", "Use the Linux x86-64 Docker router with Docker socket access."
	}
	return names, variant, ""
}

func (s *Server) polyStrataAction(ctx context.Context, w http.ResponseWriter, action, id string) {
	lib, err := s.store.ModelLibrary(ctx)
	if err != nil {
		http.Error(w, "Cannot read model library", http.StatusInternalServerError)
		return
	}
	rt := lib.PolyStrata
	if rt != nil && rt.Volume == "" {
		rt = nil
	}
	if (rt == nil) != (action == "install") {
		http.Error(w, "Installation state changed. Refresh setup", http.StatusConflict)
		return
	}
	if action == "install" || action == "update" {
		_, variant, issue := s.setupHardware(ctx)
		if issue != "" {
			http.Error(w, issue, http.StatusConflict)
			return
		}
		if rt != nil && len(rt.Bindings) > 0 {
			http.Error(w, "Switch managed models back before updating", http.StatusConflict)
			return
		}
		s.setupAsync(func(job context.Context) error {
			fresh, err := polystrata.Install(job, variant, rt, s.engineJob.report)
			if err != nil {
				return err
			}
			// A long download must not block model configuration or overwrite intervening edits.
			s.scanMu.Lock()
			defer s.scanMu.Unlock()
			latest, err := s.store.ModelLibrary(job)
			if err == nil {
				latest.PolyStrata = fresh
				err = s.EditLibrary(job, s, &latest)
			}
			if err != nil {
				fresh.Cleanup()
				return err
			}
			if rt != nil {
				rt.Cleanup()
			}
			return nil
		})
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if action == "remove" {
		if len(rt.Bindings) > 0 {
			http.Error(w, "Disable all managed models before removing PolyStrata", http.StatusConflict)
			return
		}
		lib.PolyStrata = &polystrata.Runtime{}
		if err = s.EditLibrary(ctx, s, &lib); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err = rt.Remove(ctx); err != nil {
			http.Error(w, "Runtime detached but Docker could not remove "+rt.Volume, http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	models := s.setupModels(rt)
	i := slices.IndexFunc(models, func(m setupModel) bool { return m.Name == id })
	if i < 0 || models[i].Enabled != (action == "disable") {
		http.Error(w, "Select an eligible model", http.StatusBadRequest)
		return
	}
	m := models[i]
	if action == "disable" {
		delete(rt.Bindings, id)
	} else {
		if err = inspectSetup(ctx, rt, models[i:i+1]); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		m = models[i]
		if !m.Download && m.Shards != 4 {
			http.Error(w, "All four GGUF shards must be present", http.StatusConflict)
			return
		}
		if action == "prepare" {
			if m.Prepared {
				http.Error(w, "Model already prepared", http.StatusConflict)
				return
			}
			mounts := []string{}
			if m.Mount != "" {
				mounts = append(mounts, m.Mount)
			}
			s.setupAsync(func(job context.Context) error {
				_, err := rt.Run(job, "prepare", []polystrata.Model{m.Model}, mounts, s.engineJob.report)
				return err
			})
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if _, variant, issue := s.setupHardware(ctx); issue != "" || variant != rt.Variant {
			http.Error(w, "Verify GPU compatibility and reinstall the matching runtime before enabling", http.StatusConflict)
			return
		}
		if !m.Prepared || !m.Draft || m.Shards != 4 {
			http.Error(w, "Prepare the model and MTP pack first", http.StatusConflict)
			return
		}
		if rt.Bindings == nil {
			rt.Bindings = map[string]string{}
		}
		rt.Bindings[id] = m.Source
	}
	if err = s.EditLibrary(ctx, s, &lib); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func routerContainer() string {
	if parent := os.Getenv("FANCYLM_CONTAINER_NAME"); parent != "" {
		return parent
	}
	hostname, _ := os.Hostname()
	return hostname
}
