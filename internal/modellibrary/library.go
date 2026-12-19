// Package modellibrary discovers local model artifacts for the dashboard catalog.
package modellibrary

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TheFancyRobot/FancyLM/internal/polystrata"
)

type Directory struct {
	Path   string `json:"path"`
	Engine string `json:"engine"`
}

type Model struct {
	Path   string `json:"path"`
	Engine string `json:"engine"`
}

// ModelEdit stores only explicit overrides. Nil fields follow the source catalog.
type ModelEdit struct {
	MTP            string `json:"mtp,omitempty"`
	IKMTP          string `json:"ikMtp,omitempty"`
	PolyStrataMTP  string `json:"polystrataMtp,omitempty"`
	Hybrid         string `json:"hybrid,omitempty"`
	RAMMiB         *int   `json:"ramMiB,omitempty"`
	ExpertCacheMiB *int   `json:"expertCacheMiB,omitempty"`
	Context        *int   `json:"context,omitempty"`
	Parallel       *int   `json:"parallel,omitempty"`
	Concurrency    *int   `json:"concurrencyLimit,omitempty"`
	UnloadTimeout  *int   `json:"unloadTimeout,omitempty"`
	Connect        *int   `json:"connect,omitempty"`
	KeepAlive      *int   `json:"keepalive,omitempty"`
	TLSHandshake   *int   `json:"tlsHandshake,omitempty"`
	ExpectContinue *int   `json:"expectContinue,omitempty"`
	ResponseHeader *int   `json:"responseHeader,omitempty"`
	IdleConn       *int   `json:"idleConn,omitempty"`
	Advanced       string `json:"advanced,omitempty"`
}

type Library struct {
	PolyStrata  *polystrata.Runtime  `json:"polystrata,omitempty"`
	Edits       map[string]ModelEdit `json:"edits,omitempty"`
	Directories []Directory          `json:"directories"`
	Models      []Model              `json:"models"`
}

var splitGGUF = regexp.MustCompile(`-(\d{5})-of-\d{5}\.gguf$`)
var unsafeID = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func (m Model) Name() string {
	base := filepath.Base(m.Path)
	if m.Engine == "llama.cpp" {
		return strings.TrimSuffix(base, filepath.Ext(base))
	}
	return base
}

func (m Model) ID() string {
	hash := sha256.Sum256([]byte(m.Engine + "\x00" + m.Path))
	slug := strings.Trim(unsafeID.ReplaceAllString(m.Name(), "-"), "-")
	return fmt.Sprintf("library/%s-%x", slug, hash[:6])
}

var modelIDPattern = regexp.MustCompile(`^library/[a-zA-Z0-9._-]*-[0-9a-f]{12}$`)

// IsModelID recognizes a generated ID before the persisted library is loaded.
func IsModelID(id string) bool {
	return modelIDPattern.MatchString(id)
}

func Canonical(path string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

func Scan(ctx context.Context, dirs []Directory) (Library, error) {
	lib := Library{Directories: []Directory{}, Models: []Model{}}
	seenDirs := map[Directory]bool{}
	seenModels := map[Model]bool{}
	for _, dir := range dirs {
		dir.Path = strings.TrimSpace(dir.Path)
		if !filepath.IsAbs(dir.Path) {
			return Library{}, fmt.Errorf("enter an absolute server directory: %q", dir.Path)
		}
		if dir.Engine != "llama.cpp" && dir.Engine != "vllm" && dir.Engine != "sglang" {
			return Library{}, fmt.Errorf("unknown engine %q", dir.Engine)
		}
		dir.Path = Canonical(dir.Path)
		if seenDirs[dir] {
			continue
		}
		info, err := os.Stat(dir.Path)
		if err != nil {
			return Library{}, err
		}
		if !info.IsDir() {
			return Library{}, fmt.Errorf("%s is not a directory", dir.Path)
		}
		seenDirs[dir] = true
		lib.Directories = append(lib.Directories, dir)
		err = filepath.WalkDir(dir.Path, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			name := strings.ToLower(entry.Name())
			if dir.Engine == "llama.cpp" {
				if !strings.HasSuffix(name, ".gguf") || strings.Contains(name, "mmproj") || strings.HasPrefix(name, "ggml-vocab-") {
					return nil
				}
				if shard := splitGGUF.FindStringSubmatch(name); shard != nil && shard[1] != "00001" {
					return nil
				}
			} else if entry.Name() != "config.json" {
				return nil
			}
			info, err := os.Stat(path)
			if os.IsNotExist(err) { // A dangling file link.
				return nil
			}
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			if dir.Engine != "llama.cpp" {
				path = filepath.Dir(path)
				found, err := hasCheckpoint(path)
				if err != nil || !found {
					return err
				}
			}
			key := Model{Path: Canonical(path), Engine: dir.Engine}
			if !seenModels[key] {
				seenModels[key] = true
				lib.Models = append(lib.Models, Model{Path: path, Engine: dir.Engine})
			}
			return nil
		})
		if err != nil {
			return Library{}, fmt.Errorf("scan %s: %w", dir.Path, err)
		}
	}
	slices.SortFunc(lib.Models, func(a, b Model) int {
		if cmp := strings.Compare(a.Path, b.Path); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Engine, b.Engine)
	})
	return lib, nil
}

func hasCheckpoint(path string) (bool, error) {
	for _, name := range []string{"model.safetensors", "model.safetensors.index.json"} {
		info, err := os.Stat(filepath.Join(path, name))
		if err != nil && !os.IsNotExist(err) {
			return false, err
		}
		if err == nil && info.Mode().IsRegular() {
			return true, nil
		}
	}
	return false, nil
}
