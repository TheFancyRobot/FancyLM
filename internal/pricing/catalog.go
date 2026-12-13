package pricing

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"time"
)

const catalogURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

type Quote struct {
	Model      string    `json:"model"`
	Source     string    `json:"source,omitempty"`
	Provider   string    `json:"provider,omitempty"`
	SyncedAt   time.Time `json:"syncedAt,omitzero"`
	Alias      string    `json:"alias,omitempty"`
	Discounted bool      `json:"discounted,omitempty"`
	Rates      Rates     `json:"rates"`
}

func decodeCatalog(reader io.Reader) ([]Quote, error) {
	const limit = 24 << 20
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("LiteLLM catalog too large")
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	var quotes []Quote
entriesLoop:
	for name, entry := range entries {
		var p struct {
			Provider string   `json:"litellm_provider"`
			Mode     string   `json:"mode"`
			Input    *float64 `json:"input_cost_per_token"`
			Output   *float64 `json:"output_cost_per_token"`
			Read     *float64 `json:"cache_read_input_token_cost"`
			Write    *float64 `json:"cache_creation_input_token_cost"`
		}
		if json.Unmarshal(entry, &p) != nil || name == "" {
			continue
		}
		switch p.Mode {
		case "embedding":
			if p.Output == nil {
				p.Output = new(float64)
			}
		case "chat", "completion", "responses", "rerank":
		default:
			continue
		}
		rates := Rates{Input: p.Input, Output: p.Output, CacheRead: p.Read, CacheWrite: p.Write}
		for _, v := range []*float64{p.Input, p.Output, p.Read, p.Write} {
			if v != nil {
				if *v < 0 {
					continue entriesLoop
				}
				*v = math.Round(*v*1e12) / 1e6
			}
		}
		if rates.Validate() == nil {
			quotes = append(quotes, Quote{Model: name, Rates: rates, Source: "litellm", Provider: p.Provider})
		}
	}
	if len(quotes) == 0 {
		return nil, fmt.Errorf("no usable LiteLLM prices")
	}
	sort.Slice(quotes, func(i, j int) bool { return quotes[i].Model < quotes[j].Model })
	return quotes, nil
}
