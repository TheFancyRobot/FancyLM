package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"
)

const catalogURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

type Quote struct {
	Model string `json:"model"`
	Rates Rates  `json:"rates"`
}

// Catalog is loaded only when someone requests an import. The fixed URL
// receives no request data, credentials, search terms or local model names.
type Catalog struct {
	mu      sync.Mutex
	quotes  []Quote
	expires time.Time
}

func (c *Catalog) List(ctx context.Context) ([]Quote, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.expires) {
		return c.quotes, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("LiteLLM catalog: %s", res.Status)
	}
	quotes, err := decodeCatalog(res.Body)
	if err != nil {
		return nil, err
	}
	c.quotes, c.expires = quotes, time.Now().Add(time.Hour)
	return quotes, nil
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
	for name, entry := range entries {
		var p struct {
			Mode   string   `json:"mode"`
			Input  *float64 `json:"input_cost_per_token"`
			Output *float64 `json:"output_cost_per_token"`
			Read   *float64 `json:"cache_read_input_token_cost"`
			Write  *float64 `json:"cache_creation_input_token_cost"`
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
				*v = math.Round(*v*1e12) / 1e6
			}
		}
		if rates.Validate() == nil {
			quotes = append(quotes, Quote{name, rates})
		}
	}
	if len(quotes) == 0 {
		return nil, fmt.Errorf("no usable LiteLLM prices")
	}
	sort.Slice(quotes, func(i, j int) bool { return quotes[i].Model < quotes[j].Model })
	return quotes, nil
}
