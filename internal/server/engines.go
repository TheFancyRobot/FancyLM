package server

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type setupJob struct {
	mu      sync.Mutex
	stage   string
	failure string
	cancel  context.CancelFunc
}

func (j *setupJob) report(text string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.stage = text
}

func (j *setupJob) status(cancel bool) (string, string, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if cancel && j.cancel != nil {
		j.cancel()
	}
	return j.stage, j.failure, j.cancel != nil
}

func (s *Server) setupAsync(run func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
	j := &s.engineJob
	j.mu.Lock()
	j.cancel, j.stage, j.failure = cancel, "Starting setup", ""
	j.mu.Unlock()
	go func() {
		defer cancel()
		err := run(ctx)
		j.mu.Lock()
		defer j.mu.Unlock()
		j.cancel = nil
		j.stage = "Setup complete"
		if err != nil {
			j.stage = ""
			j.failure = err.Error()
		}
	}()
}

func (s *Server) authorizeSetup(w http.ResponseWriter, r *http.Request) bool {
	if err := http.NewCrossOriginProtection().Check(r); err != nil || r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "Use a same-origin JSON request", http.StatusForbidden)
		return false
	}
	if key := s.ModelEditorKey; key != "" && subtle.ConstantTimeCompare([]byte(key), []byte(r.Header.Get("X-FancyLM-Model-Editor-Key"))) != 1 {
		http.Error(w, "Enter the model editor key", http.StatusForbidden)
		return false
	}
	return true
}

type engineEntry struct {
	Name    string   `json:"name"`
	Family  string   `json:"family"`
	Image   string   `json:"image,omitempty"`
	ImageID string   `json:"imageID,omitempty"`
	State   string   `json:"state"`
	Models  []string `json:"models"`
}

func (s *Server) engineEntries(ctx context.Context) []engineEntry {
	entries := map[string]*engineEntry{}
	add := func(name, family, image string) {
		entries[name] = &engineEntry{Name: name, Family: family, Image: image, State: "native", Models: []string{}}
	}
	for name, d := range s.cfg.GPUPlacement.Docker {
		if name != "simulated" {
			add(name, name, d.Image)
		}
	}
	for name, d := range s.cfg.Engines {
		add(name, d.Type, d.Image)
	}
	for id, m := range s.cfg.Models {
		p := m.Placement
		if p == nil || p.Engine == "simulated" {
			continue
		}
		name := p.Engine
		if p.ManagedDocker != nil {
			name = "PolyStrata (managed)"
			if entries[name] == nil {
				add(name, "polystrata", "")
				entries[name].State = "managed"
			}
		}
		if entries[name] == nil {
			add(name, name, "")
		}
		entries[name].Models = append(entries[name].Models, id)
		r := s.local.ModelRuntime(id)
		usedEngines := []string{r.Engine, r.EngineOverride}
		if r.SplitEngine == "xolotl" {
			usedEngines = append(usedEngines, r.SplitEngine)
		}
		for _, used := range usedEngines {
			if e := entries[used]; e != nil && !slices.Contains(e.Models, id) && (p.ManagedDocker == nil || used != "polystrata") {
				e.Models = append(e.Models, id)
			}
		}
	}
	result := make([]engineEntry, 0, len(entries))
	for _, e := range entries {
		if e.Image != "" {
			out, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", "--", e.Image).CombinedOutput()
			switch {
			case err == nil && strings.HasPrefix(string(out), "sha256:"):
				e.ImageID = strings.TrimSpace(string(out))
				e.State = "installed"
			case strings.Contains(strings.ToLower(string(out)), "no such image"), strings.Contains(strings.ToLower(string(out)), "no such object"):
				e.State = "missing"
			default:
				e.State = "unavailable"
			}
		}
		slices.Sort(e.Models)
		result = append(result, *e)
	}
	slices.SortFunc(result, func(a, b engineEntry) int { return cmp.Compare(a.Name, b.Name) })
	return result
}

// Docker references come exclusively from the operator's catalog. A browser
// can neither supply an image name nor request arbitrary container options.
func (s *Server) handleEngines(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if r.Method == http.MethodGet {
		stage, failure, busy := s.engineJob.status(false)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"engines": s.engineEntries(ctx), "busy": busy, "stage": stage, "failure": failure, "keyRequired": s.ModelEditorKey != ""})
		return
	}
	if !s.authorizeSetup(w, r) {
		return
	}
	var req struct {
		Name    string `json:"name"`
		Action  string `json:"action"`
		ImageID string `json:"imageID"`
	}
	if !decodeSettings(w, r, &req) {
		return
	}
	if req.Action == "cancel" {
		s.engineJob.status(true)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !s.scanMu.TryLock() {
		http.Error(w, "A catalog change is in progress", http.StatusConflict)
		return
	}
	defer s.scanMu.Unlock()
	if _, _, busy := s.engineJob.status(false); busy || s.shuttingDown.Load() {
		http.Error(w, "Another setup is in progress", http.StatusConflict)
		return
	}
	entries := s.engineEntries(ctx)
	i := slices.IndexFunc(entries, func(e engineEntry) bool { return e.Name == req.Name })
	if i < 0 || entries[i].Image == "" {
		http.Error(w, "Choose a configured Docker engine", http.StatusBadRequest)
		return
	}
	e := entries[i]
	if e.State == "unavailable" || req.ImageID != e.ImageID {
		http.Error(w, "Check Docker access and refresh the engine list", http.StatusConflict)
		return
	}
	switch req.Action {
	case "pull":
		s.setupAsync(func(job context.Context) error {
			s.engineJob.report("Pulling " + e.Name + " from its configured registry")
			if err := exec.CommandContext(job, "docker", "image", "pull", "--", e.Image).Run(); err != nil {
				if job.Err() != nil {
					return job.Err()
				}
				return errors.New("image pull failed. Check the configured tag, registry credentials and disk space")
			}
			return nil
		})
		w.WriteHeader(http.StatusAccepted)
	case "remove":
		if s.ModelEditorKey == "" {
			http.Error(w, "Removing a Docker tag requires a model editor key", http.StatusForbidden)
			return
		}
		if e.ImageID == "" || strings.Contains(e.Image, "@") || strings.HasPrefix(e.Image, "sha256:") || !strings.Contains(filepath.Base(e.Image), ":") {
			http.Error(w, "Only installed, explicitly tagged images can be removed", http.StatusBadRequest)
			return
		}
		for _, other := range entries {
			if other.ImageID == e.ImageID && len(other.Models) > 0 {
				http.Error(w, "This image still has assigned models", http.StatusConflict)
				return
			}
		}
		if err := exec.CommandContext(ctx, "docker", "image", "rm", "--", e.Image).Run(); err != nil {
			http.Error(w, "Docker could not remove the tag. Check for other consumers.", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "Unknown engine action", http.StatusBadRequest)
	}
}
