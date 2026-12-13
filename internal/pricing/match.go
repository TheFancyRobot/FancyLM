package pricing

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

type SyncConfig struct {
	Enabled       bool              `yaml:"enabled"`
	IntervalHours int               `yaml:"intervalHours,omitempty"`
	Providers     []string          `yaml:"providers,omitempty"`
	Mappings      map[string]string `yaml:"mappings,omitempty"`
}

func (c SyncConfig) Validate() error {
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
	SyncedAt time.Time `json:"syncedAt"`
	Quotes   []Quote   `json:"quotes"`
}

type Match struct {
	Source      string     `json:"source"`
	Model       string     `json:"model,omitempty"`
	BaseModel   string     `json:"baseModel,omitempty"`
	Confidence  string     `json:"confidence,omitempty"`
	Rates       *Rates     `json:"rates,omitempty"`
	Suggestions []Quote    `json:"suggestions,omitempty"`
	SyncedAt    *time.Time `json:"syncedAt,omitempty"`
	Stale       bool       `json:"stale,omitempty"`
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
		idx.exact[q.Model] = q
		key := leaf(q.Model)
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
		return Match{Source: "mapped", Model: q.Model, Confidence: "explicit", Rates: &q.Rates}
	}
	return Match{Source: "missing", Model: key}
}

func preferred(quotes []Quote, providers []string) *Quote {
	if len(quotes) == 1 {
		return &quotes[0]
	}
	for _, provider := range providers {
		var candidate *Quote
		for i, q := range quotes {
			prefix, _, ok := strings.Cut(q.Model, "/")
			if ok && strings.EqualFold(prefix, provider) {
				if candidate != nil {
					return nil
				}
				candidate = &quotes[i]
			}
		}
		if candidate != nil {
			return candidate
		}
	}
	return nil
}

func (idx *Index) Match(id, base string, providers []string) Match {
	if q, ok := idx.exact[id]; ok {
		return Match{Source: "exact", Model: id, Rates: &q.Rates, Confidence: "high"}
	}
	name := normalized(id)
	options := idx.byName[name]
	if q := preferred(options, providers); q != nil {
		return Match{Source: "normalized", Model: q.Model, Rates: &q.Rates, Confidence: "high"}
	}
	result := Match{Source: "unpriced", BaseModel: base}
	if base != "" && (len(options) == 0 || leaf(base) == name) {
		if q, ok := idx.exact[base]; ok {
			return Match{Source: "base", Model: q.Model, BaseModel: base, Rates: &q.Rates, Confidence: "medium"}
		}
		options = idx.byName[leaf(base)]
		if q := preferred(options, providers); q != nil {
			return Match{Source: "base", Model: q.Model, BaseModel: base, Rates: &q.Rates, Confidence: "medium"}
		}
	}
	// Name similarity alone never authorizes pricing a derivative as its parent.
	if len(options) == 0 {
		options = idx.byName[tune.ReplaceAllString(name, "")]
	}
	if len(options) == 0 {
		options = idx.byFamily[family(name)]
	}
	if len(options) > 0 {
		result.Source = "suggested"
		result.Confidence = "low"
		result.Suggestions = options
	}
	return result
}
