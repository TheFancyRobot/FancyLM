package pricing

import (
	"math"
	"regexp"
	"sort"
	"strings"
)

var excluded = regexp.MustCompile(`(?i)(^|[/.:_-])(free|promo|promotional|discounted|trial|spot)([/.:_-]|$)`)

// A provider listed by multiple catalogs gets one vote. Prefer its direct
// quote. Router and benchmark aggregates are fallbacks, not extra providers.
func market(options []Quote, method string) []Quote {
	priority := map[string]int{"deepinfra": 4, "novita": 4, "huggingface": 3, "litellm": 2, "openrouter": 1, "artificialanalysis": 1}
	byProvider := map[string]Quote{}
	for _, q := range options {
		if q.Discounted || excluded.MatchString(q.Model) || *q.Rates.Input == 0 && *q.Rates.Output == 0 {
			continue
		}
		name := strings.ToLower(q.Provider)
		key := strings.NewReplacer("-", "", "_", "").Replace(name)
		if key == "fireworksai" {
			key = "fireworks"
		}
		if key == "togetherai" {
			key = "together"
		}
		old, ok := byProvider[key]
		if !ok || priority[q.Source] > priority[old.Source] || priority[q.Source] == priority[old.Source] && q.Model < old.Model {
			byProvider[key] = q
		}
	}
	var rows, aggregates []Quote
	for provider, q := range byProvider {
		if method == "median" && (provider == "openrouter" || provider == "artificialanalysis") {
			aggregates = append(aggregates, q)
		} else {
			rows = append(rows, q)
		}
	}
	if len(rows) == 0 {
		rows = aggregates
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Model < rows[j].Model })
	return rows
}

func median(values []float64) *float64 {
	n := len(values)
	if n == 0 {
		return nil
	}
	sort.Float64s(values)
	return new(math.Round((values[(n-1)/2]+values[n/2])*5e5) / 1e6)
}

func medianRates(rows []Quote) Rates {
	var fields [4][]float64
	for _, q := range rows {
		for i, v := range []*float64{q.Rates.Input, q.Rates.Output, q.Rates.CacheRead, q.Rates.CacheWrite} {
			if v != nil {
				fields[i] = append(fields[i], *v)
			}
		}
	}
	return Rates{Input: median(fields[0]), Output: median(fields[1]), CacheRead: median(fields[2]), CacheWrite: median(fields[3])}
}

func (c SyncConfig) strategy() string {
	if c.Strategy != "" {
		return c.Strategy
	}
	if len(c.Providers) > 0 {
		return "preferred"
	}
	return "median"
}

func (c SyncConfig) selectPrice(options []Quote, name, source string) Match {
	rows := market(options, c.strategy())
	if len(rows) == 0 {
		return Match{}
	}
	m := Match{Model: name, Source: source, Confidence: "high", Method: c.strategy()}
	if source == "base" {
		m.Confidence = "medium"
	}
	if source == "exact" && m.Method == "preferred" {
		for _, q := range rows {
			if q.Model == name {
				m.Model = q.Model
				m.Rates = &q.Rates
				m.Contributors = []Quote{q}
				return m
			}
		}
	}
	switch m.Method {
	case "median":
		if len(rows) > 1 {
			rates := medianRates(rows)
			m.Rates = &rates
			m.Contributors = rows
			return m
		}
	case "preferred":
		if len(rows) > 1 {
			for _, provider := range c.Providers {
				for _, q := range rows {
					if strings.EqualFold(provider, q.Provider) {
						m.Model = q.Model
						m.Rates = &q.Rates
						m.Contributors = []Quote{q}
						return m
					}
				}
			}
			return Match{}
		}
	case "cheapest":
		// Equal input and output volumes. Select one real quote, not a
		// combination of different providers' cheapest individual fields.
		cost := func(q Quote) float64 { return *q.Rates.Input + *q.Rates.Output }
		sort.SliceStable(rows, func(i, j int) bool { return cost(rows[i]) < cost(rows[j]) })
	default:
		return Match{}
	}
	m.Model = rows[0].Model
	m.Rates = &rows[0].Rates
	m.Contributors = rows[:1]
	return m
}
