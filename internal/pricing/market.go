package pricing

import (
	"math"
	"regexp"
	"sort"
	"strings"
)

var excluded = regexp.MustCompile(`(?i)(^|[/.:_-])(free|promo|promotional|discounted|trial|spot)([/.:_-]|$)`)

var providerSeparators = strings.NewReplacer("-", "", "_", "")

func providerKey(provider string) string {
	key := providerSeparators.Replace(strings.ToLower(provider))
	switch key {
	case "fireworksai":
		return "fireworks"
	case "togetherai":
		return "together"
	default:
		return key
	}
}

func lessPrice(a, b Quote) bool {
	left := *a.Rates.Input + *a.Rates.Output
	right := *b.Rates.Input + *b.Rates.Output
	if left == right {
		return a.Model < b.Model
	}
	return left < right
}

// A provider listed by multiple catalogs gets one vote. Prefer its direct
// quote. Router and benchmark aggregates are fallbacks, not extra providers.
func market(options []Quote, method string) []Quote {
	priority := map[string]int{"deepinfra": 4, "novita": 4, "huggingface": 3, "litellm": 2, "openrouter": 1, "artificialanalysis": 1}
	byProvider := map[string]Quote{}
	for _, q := range options {
		if q.Discounted || excluded.MatchString(q.Model) || *q.Rates.Input == 0 && *q.Rates.Output == 0 {
			continue
		}
		key := providerKey(q.Provider)
		old, ok := byProvider[key]
		prefer := q.Model < old.Model
		if ok && method == "cheapest" {
			prefer = lessPrice(q, old)
		}
		if !ok || priority[q.Source] > priority[old.Source] || priority[q.Source] == priority[old.Source] && prefer {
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
					if providerKey(provider) == providerKey(q.Provider) {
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
		sort.Slice(rows, func(i, j int) bool { return lessPrice(rows[i], rows[j]) })
	default:
		return Match{}
	}
	m.Model = rows[0].Model
	m.Rates = &rows[0].Rates
	m.Contributors = rows[:1]
	return m
}
