package pricing

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

type SyncConfig struct {
	Strategy      string            `yaml:"strategy,omitempty"`
	Families      map[string]string `yaml:"families,omitempty"`
	HuggingFace   bool              `yaml:"huggingFace,omitempty"`
	Enabled       bool              `yaml:"enabled"`
	IntervalHours int               `yaml:"intervalHours,omitempty"`
	Providers     []string          `yaml:"providers,omitempty"`
	Mappings      map[string]string `yaml:"mappings,omitempty"`
}

func (c SyncConfig) Validate() error {
	switch c.Strategy {
	case "", "median", "cheapest", "preferred", "explicit":
	default:
		return fmt.Errorf("unknown priceSync.strategy %q", c.Strategy)
	}
	if c.Strategy == "preferred" && len(c.Providers) == 0 {
		return fmt.Errorf("priceSync.strategy preferred requires providers")
	}
	for family, target := range c.Families {
		if family == "" || normalized(family) != family || strings.TrimSpace(family) != family || strings.TrimSpace(target) == "" || strings.TrimSpace(target) != target {
			return fmt.Errorf("priceSync.families requires normalized lowercase names and exact price keys")
		}
	}
	if c.IntervalHours < 0 || c.IntervalHours > 8760 {
		return fmt.Errorf("priceSync.intervalHours must be between 0 (daily) and 8760")
	}
	for _, provider := range c.Providers {
		if strings.TrimSpace(provider) == "" || strings.ContainsAny(provider, "/ \t\r\n") {
			return fmt.Errorf("priceSync.providers requires provider prefixes without slashes")
		}
	}
	for id, key := range c.Mappings {
		if id == "" || key == "" || strings.TrimSpace(id) != id || strings.TrimSpace(key) != key {
			return fmt.Errorf("priceSync.mappings requires a model ID and LiteLLM key")
		}
	}
	return nil
}

func (c SyncConfig) Interval() time.Duration {
	if c.IntervalHours == 0 {
		return 24 * time.Hour
	}
	return time.Duration(c.IntervalHours) * time.Hour
}

type Snapshot struct {
	SyncedAt time.Time         `json:"syncedAt"`
	Parents  map[string]string `json:"parents,omitempty"`
	Failed   []string          `json:"failed,omitempty"`
	Quotes   []Quote           `json:"quotes"`
}

type Match struct {
	Method       string     `json:"method,omitempty"`
	Lineage      []string   `json:"lineage,omitempty"`
	Contributors []Quote    `json:"contributors,omitempty"`
	Source       string     `json:"source"`
	Model        string     `json:"model,omitempty"`
	BaseModel    string     `json:"baseModel,omitempty"`
	Confidence   string     `json:"confidence,omitempty"`
	Rates        *Rates     `json:"rates,omitempty"`
	Suggestions  []Quote    `json:"suggestions,omitempty"`
	SyncedAt     *time.Time `json:"syncedAt,omitempty"`
	Stale        bool       `json:"stale,omitempty"`
}

// Index and all returned rates are immutable for the lifetime of a snapshot.
type Index struct {
	exact    map[string]Quote
	byName   map[string][]Quote
	byFamily map[string][]Quote
}

func NewIndex(quotes []Quote) *Index {
	idx := &Index{exact: make(map[string]Quote), byName: make(map[string][]Quote), byFamily: make(map[string][]Quote)}
	for _, q := range quotes {
		if q.Source == "" {
			q.Source = "litellm"
		}
		if q.Provider == "" {
			q.Provider, _, _ = strings.Cut(q.Model, "/")
		}
		idx.exact[q.Model] = q
		_, id, ok := strings.Cut(q.Model, "::")
		if !ok {
			id = q.Model
		}
		key := leaf(id)
		if q.Alias != "" && leaf(q.Alias) != key {
			idx.byName[leaf(q.Alias)] = append(idx.byName[leaf(q.Alias)], q)
		}
		idx.byName[key] = append(idx.byName[key], q)
		if group := family(key); group != "" {
			idx.byFamily[group] = append(idx.byFamily[group], q)
		}
	}
	return idx
}

func leaf(id string) string {
	return strings.ToLower(id[strings.LastIndex(id, "/")+1:])
}

var (
	digit = regexp.MustCompile("[0-9]")
	shard = regexp.MustCompile("-[0-9]{5}-of-[0-9]{5}$")
	quant = regexp.MustCompile(`[:._-](?:(?:ud|ad|i1)-)?(?:i?q[0-9](?:_[a-z0-9]+)*|bf16|f16|f32)(?:-[0-9]+(?:gpu|k))?$`)
	tune  = regexp.MustCompile(`-(?:abliterated|uncensored|mtp|heretic)(?:-.*)?$`)
)

// Group derivatives for review only. Keep every numeric component so a
// different version, parameter count or context length cannot join the group.
func family(name string) string {
	parts := strings.Split(name, "-")
	group := parts[0]
	for _, part := range parts[1:] {
		if digit.MatchString(part) {
			group += "-" + part
		}
	}
	if !digit.MatchString(group) || len(group) < 5 {
		return ""
	}
	return group
}

// Strip packaging only on the local side. Public keys such as :free, version
// numbers, parameter counts, instruction variants and fine-tunes stay distinct.
func normalized(id string) string {
	name := strings.TrimSuffix(leaf(id), ".gguf")
	name = shard.ReplaceAllString(name, "")
	name = quant.ReplaceAllString(name, "")
	name = strings.TrimSuffix(name, "-gguf")
	if vendor, rest, ok := strings.Cut(name, "_"); ok && vendor != "" && strings.HasPrefix(rest, vendor) {
		name = rest
	}
	return name
}

func (idx *Index) Lookup(key string) Match {
	if q, ok := idx.exact[key]; ok {
		return Match{Source: "mapped", Model: q.Model, Confidence: "explicit", Rates: &q.Rates, Contributors: []Quote{q}}
	}
	return Match{Source: "missing", Model: key}
}

func (idx *Index) Match(id string, parents []string, cfg SyncConfig) Match {
	name := normalized(id)
	result := Match{Source: "unpriced", Lineage: parents}
	if len(parents) > 0 {
		result.BaseModel = parents[0]
	}
	for _, candidate := range append([]string{name}, parents...) {
		key := normalized(candidate)
		target := cfg.Families[key]
		if target == "" {
			target = cfg.Families[tune.ReplaceAllString(key, "")]
		}
		if target != "" {
			m := idx.Lookup(target)
			if m.Rates != nil {
				m.Source = "equivalent"
			}
			m.Lineage = parents
			return m
		}
	}
	options := idx.byName[name]
	if cfg.strategy() != "explicit" {
		source := "normalized"
		if _, ok := idx.exact[id]; ok {
			source = "exact"
			name = id
		}
		if m := cfg.selectPrice(options, name, source); m.Rates != nil {
			return m
		}
		if len(options) == 0 {
			for i, base := range parents {
				options = idx.byName[normalized(base)]
				if len(options) == 0 {
					continue
				}
				if m := cfg.selectPrice(options, normalized(base), "base"); m.Rates != nil {
					m.BaseModel = base
					m.Lineage = parents[:i+1]
					return m
				}
				break
			}
		}
	}
	// A name-only resemblance can prompt review, never automatic inheritance.
	if len(options) == 0 {
		options = idx.byName[tune.ReplaceAllString(name, "")]
	}
	if len(options) == 0 {
		for _, q := range idx.byFamily[family(name)] {
			if compatibleVariants(name, leaf(q.Model)) {
				options = append(options, q)
			}
		}
	}
	if len(options) > 0 {
		result.Source = "suggested"
		result.Confidence = "low"
		result.Suggestions = options
	}
	return result
}

func compatibleVariants(a, b string) bool {
	for _, token := range []string{"flash", "max", "omni", "mini", "pro", "turbo", "ultra", "thinking", "lite", "air"} {
		part := "-" + token + "-"
		if strings.Contains("-"+a+"-", part) != strings.Contains("-"+b+"-", part) {
			return false
		}
	}
	return true
}
