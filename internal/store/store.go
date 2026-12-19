// Package store defines the data access contracts for FancyLM's persisted
// data. It holds the domain types and repository interfaces only; concrete
// backends live in subpackages such as store/sqlite. Callers depend on the
// interfaces here so a backend can be swapped or faked without touching them.
package store

import (
	"context"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/TheFancyRobot/FancyLM/internal/pricing"
)

// Store is the root of data access. It groups one repository per kind of
// persisted data and owns the lifecycle of the databases behind them.
// Captures live in their own database, separate from activity and cache.
type Store interface {
	PriceCatalog(context.Context) (pricing.Snapshot, error)
	SavePriceCatalog(context.Context, pricing.Snapshot) error
	ModelPriceMappings(context.Context) (map[string]string, error)
	ModelPricing(context.Context) (map[string]pricing.Rates, error)
	PolyStrataOverrides(context.Context) (map[string]config.PolyStrataSplit, error)
	ModelEngines(context.Context) (map[string]string, error)
	ModelAliasEdits(context.Context) (map[string]string, error)
	SaveModelAliasEdits(context.Context, map[string]*string) error
	ModelLabels(context.Context) (map[string]string, error)
	SaveModelSettings(context.Context, string, ModelSettings) error
	ThinkingTagOverrides(ctx context.Context, modelID string) (global, model *bool, err error)
	SaveGlobalThinkingTagOverride(context.Context, *bool) error
	ModelLibrary(context.Context) (modellibrary.Library, error)
	SaveModelLibrary(context.Context, modellibrary.Library) error
	IdleTimeouts(context.Context) (map[string]int, error)
	SaveIdleTimeout(context.Context, string, *int) error
	// Activity returns the repository for request activity log rows.
	Activity() ActivityRepository

	// Cache returns the repository for cached key/blob records.
	Cache() CacheRepository

	// Captures returns the repository for request/response captures.
	Captures() CaptureRepository

	// IsInMemory reports whether the activity database is not persisted to
	// disk. In-memory stores are bounded by pruning rather than by disk.
	IsInMemory() bool

	// Close releases the backing databases. It is safe to call more than once.
	Close() error
}

type ModelSettings struct {
	UpdatePolyStrata     bool
	PolyStrata           *config.PolyStrataSplit
	PriceMapping         *string
	UpdatePricing        bool
	Pricing              *pricing.Rates
	Engine               *string // nil preserves the selection, empty restores the YAML default
	Label                string
	Seconds              *int
	UpdateThinkingTags   bool
	SuppressThinkingTags *bool
}

// ActivityRepository persists and queries activity log entries.
type ActivityRepository interface {
	// Insert stores an entry and returns it with its assigned ID. A zero
	// Timestamp is replaced with the current time.
	Insert(ctx context.Context, entry ActivityLogEntry) (ActivityLogEntry, error)

	// List returns one page of entries matching the query, newest first
	// unless the query says otherwise. Page and Limit are normalized with
	// ActivityQuery.WithDefaults before use.
	List(ctx context.Context, query ActivityQuery) (ActivityPage, error)

	// Stats aggregates totals and speed histograms over the matching entries.
	// Persisted model spend can outlive the in-memory activity rows.
	Stats(ctx context.Context, query ActivityStatsQuery) (ActivityStats, error)

	// Prune deletes all but the newest maxRows entries. A maxRows of zero or
	// less is a no-op.
	Prune(ctx context.Context, maxRows int) error
}
