package config

import (
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"

	"gopkg.in/yaml.v3"
)

// LoadConfigFromReader expands macros, applies defaults, and validates the
// configuration, normalizing legacy and selected router settings.
func LoadConfigFromReader(r io.Reader) (Config, error) {
	return loadConfigFromReader(r, nil)
}

func loadConfigFromReader(r io.Reader, library []modellibrary.Model) (Config, error) {
	return loadCatalog(r, modellibrary.Library{Models: library})
}

func loadCatalog(r io.Reader, library modellibrary.Library) (Config, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return Config{}, err
	}
	yamlStr := string(data)

	// Phase 1: Substitute all ${env.VAR} macros at string level
	// This is safe because env values are simple strings without YAML formatting
	yamlStr, err = substituteEnvMacros(yamlStr)
	if err != nil {
		return Config{}, err
	}

	raw, macroConfig, err := resolveConfigMacros(yamlStr)
	if err != nil {
		return Config{}, err
	}

	var node yaml.Node
	if err = node.Encode(raw); err != nil {
		return Config{}, err
	}

	// Decode the resolved values into the full Config with defaults.
	config := Config{
		SuppressThinkingTags: true,

		HealthCheckTimeout: 120,
		StartPort:          5800,
		LogLevel:           "info",
		LogTimeFormat:      "",
		LogToStdout:        LogToStdoutProxy,
		MetricsMaxInMemory: 1000,
		CaptureBuffer:      5,
		GlobalTTL:          300,
		GPUPlacement:       GPUPlacement{ReserveMiB: 1024, WaitSeconds: 120},
		UnloadTimeout:      DEFAULT_UNLOAD_TIMEOUT,
		MaxRequestBodyMB:   DEFAULT_MAX_REQUEST_BODY_MB,
		UI: UIConfig{Activity: UIActivityConfig{SessionID: []string{
			"X-Session-ID",
			"X-Litellm-Session-Id",
		}}},
	}
	if err = node.Decode(&config); err != nil {
		return Config{}, err
	}
	config.Macros = macroConfig.Macros
	for modelID, modelConfig := range config.Models {
		modelConfig.Macros = macroConfig.Models[modelID].Macros
		config.Models[modelID] = modelConfig
	}

	if config.HealthCheckTimeout < 15 {
		config.HealthCheckTimeout = 15
	}

	if library.PolyStrata != nil && library.PolyStrata.Bindings[PolyStrataDownload.ID()] == PolyStrataDownload.Path {
		library.Models = append(library.Models, PolyStrataDownload)
	}
	if err := config.addLibraryModels(library.Models); err != nil {
		return Config{}, err
	}
	if err := config.applyModelEdits(library.Edits, macroConfig.Models); err != nil {
		return Config{}, err
	}

	if err := config.applyPolyStrata(library); err != nil {
		return Config{}, err
	}
	if err := config.PriceSync.Validate(); err != nil {
		return Config{}, err
	}
	for id, rates := range config.Pricing {
		if id == "" || strings.TrimSpace(id) != id {
			return Config{}, fmt.Errorf("pricing requires a model ID")
		}
		if err := rates.Validate(); err != nil {
			return Config{}, fmt.Errorf("pricing for %q: %w", id, err)
		}
	}
	if err := config.preparePlacement(); err != nil {
		return Config{}, err
	}

	// Apply defaults for performance config when section is missing
	if config.Performance.Every == 0 {
		config.Performance.Every = 5 * time.Second
	}
	if err = config.Performance.Validate(); err != nil {
		return Config{}, fmt.Errorf("performance: %w", err)
	}

	if config.StartPort < 1 {
		return Config{}, fmt.Errorf("startPort must be greater than 1")
	}

	if config.GlobalTTL < 0 {
		return Config{}, fmt.Errorf("globalTTL must be >= 0")
	}

	if config.UnloadTimeout < 0 {
		return Config{}, fmt.Errorf("unloadTimeout must be >= 0")
	}
	if config.UnloadTimeout == 0 {
		config.UnloadTimeout = DEFAULT_UNLOAD_TIMEOUT
	}

	if config.GlobalConcurrencyLimit < 0 {
		return Config{}, fmt.Errorf("globalConcurrencyLimit must be >= 0")
	}

	if config.MaxRequestBodyMB < 1 {
		return Config{}, fmt.Errorf("maxRequestBodyMB must be >= 1")
	}

	config.UI.Activity.SessionID = normalizeHeaderNames(config.UI.Activity.SessionID)

	if config.Store != nil {
		if err := validateStore(config.Store); err != nil {
			return Config{}, err
		}
	}

	// Apply default for upstream.ignorePaths when not specified. The default
	// matches common static-asset suffixes so they do not trigger a swap.
	if len(config.Upstream.IgnorePaths) == 0 {
		config.Upstream.IgnorePaths = DefaultUpstreamIgnorePaths()
	}

	if err := config.Security.CORS.Validate(); err != nil {
		return Config{}, fmt.Errorf("security.cors: %w", err)
	}

	if _, _, _, err := ParseLogToStdout(config.LogToStdout); err != nil {
		return Config{}, err
	}

	// Populate the aliases map
	config.aliases = make(map[string]string)
	for modelName, modelConfig := range config.Models {
		for _, alias := range modelConfig.Aliases {
			if alias == modelName {
				return Config{}, fmt.Errorf("model %s alias must not equal its own model ID", modelName)
			}
			if _, found := config.aliases[alias]; found {
				return Config{}, fmt.Errorf("duplicate alias %s found in model: %s", alias, modelName)
			}
			config.aliases[alias] = modelName
		}
	}

	// Sort model IDs for deterministic validation and normalization.
	modelIds := make([]string, 0, len(config.Models))
	for modelId := range config.Models {
		modelIds = append(modelIds, modelId)
	}
	sort.Strings(modelIds)

	for _, modelId := range modelIds {
		modelConfig := config.Models[modelId]
		modelConfig.HealthCheckTimeout = config.HealthCheckTimeout
		if modelId == ComfyUIModelID {
			if modelConfig.ConcurrencyLimit < comfyUIConcurrencyLimit {
				modelConfig.ConcurrencyLimit = comfyUIConcurrencyLimit
			}
			modelConfig.Compat.IgnoreWebsockets = true
		}

		// set model TTL to globalTTL it is the default value
		if modelConfig.UnloadAfter == MODEL_CONFIG_DEFAULT_TTL {
			modelConfig.IdleInherited = true
			modelConfig.UnloadAfter = config.GlobalTTL
		}

		if modelConfig.UnloadAfter < 0 {
			return Config{}, fmt.Errorf("model %s: invalid TTL value %d", modelId, modelConfig.UnloadAfter)
		}

		// set model unloadTimeout to the global value when left at the default
		if modelConfig.UnloadTimeout < 0 {
			return Config{}, fmt.Errorf("model %s: invalid unloadTimeout value %d", modelId, modelConfig.UnloadTimeout)
		}
		if modelConfig.UnloadTimeout == 0 {
			modelConfig.UnloadTimeout = config.UnloadTimeout
		}

		if err := modelConfig.Capabilities.Validate(); err != nil {
			return Config{}, fmt.Errorf("model %s: %w", modelId, err)
		}
		if err := validateModelCapacity(modelConfig); err != nil {
			return Config{}, fmt.Errorf("model %s: %w", modelId, err)
		}

		// Auto-register setParamsByID keys as aliases (skip the model's own ID)
		for key := range modelConfig.Filters.SetParamsByID {
			if key == modelId {
				continue
			}
			if _, exists := config.Models[key]; exists {
				return Config{}, fmt.Errorf("model %s filters.setParamsByID: key '%s' conflicts with an existing model ID", modelId, key)
			}
			if existingModel, exists := config.aliases[key]; exists {
				if existingModel != modelId {
					return Config{}, fmt.Errorf("duplicate alias '%s' in model %s filters.setParamsByID, already used by model %s", key, modelId, existingModel)
				}
				continue // already registered as explicit alias for this model
			}
			config.aliases[key] = modelId
			modelConfig.Aliases = append(modelConfig.Aliases, key)
		}

		if _, err := url.Parse(modelConfig.Proxy); err != nil {
			return Config{}, fmt.Errorf("model %s: invalid proxy URL: %w", modelId, err)
		}

		if modelConfig.SendLoadingState == nil {
			v := config.SendLoadingState
			modelConfig.SendLoadingState = &v
		}

		config.Models[modelId] = modelConfig
	}

	// Normalize routing config. The legacy top-level `matrix`/`groups` keys and
	// the new `routing.router` block are mutually exclusive: a config may use
	// either style, never both.
	hasTopLevel := config.Matrix != nil || config.Groups != nil
	rtr := config.Routing.Router
	hasRouting := rtr.Use != "" || rtr.Settings.Matrix != nil || len(rtr.Settings.Groups) > 0 || rtr.Settings.Capacity != nil

	if hasTopLevel && hasRouting {
		return Config{}, fmt.Errorf("config uses both the legacy top-level 'matrix'/'groups' keys and the new 'routing.router' block; please migrate the top-level keys into 'routing.router' and remove them")
	}

	if !hasTopLevel {
		// Multiple engines may be defined under routing.router.settings;
		// routing.router.use selects which one is active, so there is no conflict.
		rs := config.Routing.Router.Settings
		switch config.Routing.Router.Use {
		case "gpu":
			// Dynamic models share the capacity router and process scheduler.
		case "capacity":
			if err := ValidateCapacity(rs.Capacity, config.Models); err != nil {
				return Config{}, fmt.Errorf("routing.router.settings.capacity: %w", err)
			}
		case "matrix":
			if rs.Matrix == nil {
				return Config{}, fmt.Errorf("routing.router.use is 'matrix' but routing.router.settings.matrix is not set")
			}
			config.Matrix = rs.Matrix
		case "group", "":
			config.Groups = rs.Groups
		default:
			return Config{}, fmt.Errorf("routing.router.use: unknown router %q (valid: group, matrix, capacity, gpu)", config.Routing.Router.Use)
		}
	}

	// groups XOR matrix
	if config.Matrix != nil && len(config.Groups) > 0 {
		return Config{}, fmt.Errorf("config cannot use both 'groups' and 'matrix'")
	}

	if config.Matrix != nil {
		if err := ValidateMatrix(config.Matrix, config.Models); err != nil {
			return Config{}, fmt.Errorf("matrix: %w", err)
		}
	} else if rtr.Use != "capacity" && rtr.Use != "gpu" {
		config = AddDefaultGroupToConfig(config)

		// Validate group members
		memberUsage := make(map[string]string)
		for groupID, groupConfig := range config.Groups {
			prevSet := make(map[string]bool)
			for _, member := range groupConfig.Members {
				if _, found := prevSet[member]; found {
					return Config{}, fmt.Errorf("duplicate model member %s found in group: %s", member, groupID)
				}
				prevSet[member] = true

				if existingGroup, exists := memberUsage[member]; exists {
					return Config{}, fmt.Errorf("model member %s is used in multiple groups: %s and %s", member, existingGroup, groupID)
				}
				memberUsage[member] = groupID
			}
		}
	}

	// Build the canonical Config.Routing from the effective result. Both legacy
	// and new-style configs converge here. The Matrix pointer is shared so the
	// compiled matrix program stays in one place.
	if config.Matrix != nil {
		config.Routing.Router.Use = "matrix"
	} else if rtr.Use != "capacity" && rtr.Use != "gpu" {
		config.Routing.Router.Use = "group"
	}
	config.Routing.Router.Settings.Matrix = config.Matrix
	config.Routing.Router.Settings.Groups = config.Groups

	if config.Routing.Scheduler.Use == "" {
		config.Routing.Scheduler.Use = "fifo"
	}
	if config.Routing.Scheduler.Use != "fifo" {
		return Config{}, fmt.Errorf("routing.scheduler.use: unknown scheduler %q (valid: fifo)", config.Routing.Scheduler.Use)
	}
	for modelID := range config.Routing.Scheduler.Settings.Fifo.Priority {
		if _, found := config.RealModelName(modelID); !found {
			return Config{}, fmt.Errorf("routing.scheduler.settings.fifo.priority references unknown model %q", modelID)
		}
	}

	// Clean up hooks preload
	if len(config.Hooks.OnStartup.Preload) > 0 {
		var toPreload []string
		for _, modelID := range config.Hooks.OnStartup.Preload {
			modelID = strings.TrimSpace(modelID)
			if modelID == "" {
				continue
			}
			if real, found := config.RealModelName(modelID); found {
				toPreload = append(toPreload, real)
			}
		}
		config.Hooks.OnStartup.Preload = toPreload
	}

	// Validate API keys (env macros already substituted at string level)
	for i, apikey := range config.RequiredAPIKeys {
		if apikey == "" {
			return Config{}, fmt.Errorf("empty api key found in apiKeys")
		}
		if strings.Contains(apikey, " ") {
			return Config{}, fmt.Errorf("apiKeys[%d]: api key cannot contain spaces", i)
		}
		config.RequiredAPIKeys[i] = apikey
	}

	if err := ValidatePeerNamespace(config); err != nil {
		return Config{}, err
	}
	config.peerModels = newPeerModels(config)

	if err := validateModelAliases(config); err != nil {
		return Config{}, err
	}

	if err := validateSelectors(config); err != nil {
		return Config{}, err
	}

	if err := validateProfiles(config); err != nil {
		return Config{}, err
	}

	if err := validateTailcatConfig(&config); err != nil {
		return Config{}, err
	}

	return config, nil
}

func validateModelAliases(config Config) error {
	for name, target := range config.ModelAliases {
		if name == "" || strings.TrimSpace(name) != name || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return fmt.Errorf("aliases: invalid alias name %q", name)
		}
		if target == "" || strings.TrimSpace(target) != target {
			return fmt.Errorf("aliases.%s: invalid target %q", name, target)
		}
		if _, ok := config.Models[name]; ok {
			return fmt.Errorf("aliases.%s conflicts with an existing model ID", name)
		}
		if _, ok := config.aliases[name]; ok {
			return fmt.Errorf("aliases.%s conflicts with an existing model alias", name)
		}
		if _, ok := config.Selectors[name]; ok {
			return fmt.Errorf("aliases.%s conflicts with a selector", name)
		}
		if _, ok := config.ModelAliases[target]; ok {
			return fmt.Errorf("aliases.%s references top-level alias %q; alias chaining is not supported", name, target)
		}
		// The store containing the dashboard library is opened only after
		// this first config load. Like discovered peers, these IDs can be
		// temporarily absent from the catalog.
		if _, ok := config.Selectors[target]; ok || modellibrary.IsModelID(target) {
			continue
		}
		if _, found := config.ResolveBaseModel(target); !found {
			return fmt.Errorf("aliases.%s references unknown model %q", name, target)
		}
	}
	return nil
}

func validateProfiles(config Config) error {
	for profileName, profile := range config.Profiles {
		if strings.TrimSpace(profileName) == "" {
			return fmt.Errorf("profiles: profile names cannot be empty")
		}
		if len(profile.Pins) == 0 {
			return fmt.Errorf("profiles.%s.pins must contain at least one entry", profileName)
		}
		for pin, target := range profile.Pins {
			if strings.TrimSpace(pin) == "" {
				return fmt.Errorf("profiles.%s.pins: pin names cannot be empty", profileName)
			}
			if _, alias := config.ModelAliases[target]; target == "" || alias {
				continue
			}
			if _, found := config.ResolveBaseModel(target); !found {
				if _, found := config.Selectors[target]; found {
					continue
				}
				return fmt.Errorf("profiles.%s.pins.%s references unknown model %q", profileName, pin, target)
			}
		}
	}
	if profile := config.Hooks.OnStartup.Profile; profile != "" {
		if _, found := config.Profiles[profile]; !found {
			return fmt.Errorf("hooks.on_startup.profile references unknown profile %q", profile)
		}
	}
	return nil
}

func normalizeHeaderNames(names []string) []string {
	normalized := make([]string, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, name)
	}
	return normalized
}

// validateStore checks the store section: store.path must be a writable file
// location, and so must the captures file derived from it when captures are
// persisted.
func validateStore(st *Store) error {
	if err := validateStorePath("store.path", strings.TrimSpace(st.Path)); err != nil {
		return err
	}
	if capturesPath := st.CapturesPath(); capturesPath != "" {
		if err := validateStorePath("store.persistCaptures", capturesPath); err != nil {
			return err
		}
	}
	return nil
}

// ValidateAliasEdit checks a candidate routing snapshot without modifying the
// catalog shared with active requests.
func (c Config) ValidateAliasEdit() error {
	if err := validateModelAliases(c); err != nil {
		return err
	}
	if err := ValidatePeerNamespace(c); err != nil {
		return err
	}
	if err := validateSelectors(c); err != nil {
		return err
	}
	if err := validateProfiles(c); err != nil {
		return err
	}
	if c.Tailcat != nil {
		tc := *c.Tailcat
		c.Tailcat = &tc
		return validateTailcatConfig(&c)
	}
	return nil
}
