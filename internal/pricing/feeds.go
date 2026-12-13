package pricing

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
)

var publicFeeds = map[string]string{
	"litellm":            catalogURL,
	"openrouter":         "https://openrouter.ai/api/v1/models",
	"huggingface":        "https://router.huggingface.co/v1/models",
	"deepinfra":          "https://api.deepinfra.com/v1/models",
	"novita":             "https://api.novita.ai/v3/openai/models",
	"artificialanalysis": "https://artificialanalysis.ai/api/v2/language/models/free",
}

var client = http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func download(ctx context.Context, url, key string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("x-api-key", key)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("catalog returned %s", res.Status)
	}
	return res.Body, nil
}

func Fetch(ctx context.Context, old Snapshot) (Snapshot, error) {
	return fetchFeeds(ctx, old, os.Getenv("FANCYLM_ARTIFICIAL_ANALYSIS_API_KEY"), download)
}

// Each feed has its own last successful timestamp. A partial outage must
// neither erase explicit links nor turn yesterday's quotes into fresh prices.
func fetchFeeds(ctx context.Context, old Snapshot, aaKey string, get func(context.Context, string, string) (io.ReadCloser, error)) (Snapshot, error) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	snap := Snapshot{Parents: old.Parents}
	success := 0
	for source, url := range publicFeeds {
		key := ""
		if source == "artificialanalysis" {
			if aaKey == "" {
				continue
			}
			key = aaKey
		}
		wg.Go(func() {
			var quotes []Quote
			body, err := get(ctx, url, key)
			if err == nil {
				defer body.Close()
				if source == "litellm" {
					quotes, err = decodeCatalog(body)
				} else {
					quotes, err = decodeFeed(source, body)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil || len(quotes) == 0 {
				snap.Failed = append(snap.Failed, source)
				for _, q := range old.Quotes {
					if q.Source == "" {
						q.Source = "litellm"
						q.SyncedAt = old.SyncedAt
					}
					if q.Source == source {
						snap.Quotes = append(snap.Quotes, q)
					}
				}
				return
			}
			success++
			now := time.Now().UTC()
			for i := range quotes {
				quotes[i].SyncedAt = now
			}
			snap.Quotes = append(snap.Quotes, quotes...)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	if success == 0 {
		return Snapshot{}, fmt.Errorf("no price feed available")
	}
	snap.SyncedAt = time.Now().UTC()
	sort.Strings(snap.Failed)
	sort.Slice(snap.Quotes, func(i, j int) bool { return snap.Quotes[i].Model < snap.Quotes[j].Model })
	return snap, nil
}

func feedRate(raw gjson.Result, scale float64) *float64 {
	if !raw.Exists() || raw.Type == gjson.Null {
		return nil
	}
	v, err := strconv.ParseFloat(raw.String(), 64)
	if err != nil || v < 0 {
		return new(-1.0)
	}
	return new(math.Round(v*scale*1e6) / 1e6)
}

func decodeFeed(source string, r io.Reader) ([]Quote, error) {
	const limit = 24 << 20
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit || !gjson.ValidBytes(data) {
		return nil, fmt.Errorf("invalid %s catalog", source)
	}
	var quotes []Quote
	seen := map[string]bool{}
	items := gjson.GetBytes(data, "data")
	if !items.IsArray() {
		return nil, fmt.Errorf("expected an array in %s catalog data", source)
	}
	for _, m := range items.Array() {
		id := m.Get("id").String()
		if source == "artificialanalysis" {
			id = m.Get("slug").String()
		}
		if id == "" {
			continue
		}
		add := func(provider string, p gjson.Result, scale float64, input, output, read, write string, discount bool) {
			if provider == "" {
				return
			}
			key := source + "::" + id
			if source == "huggingface" {
				key = source + "::" + provider + "/" + id
			}
			rate := func(field string) *float64 {
				if field == "" {
					return nil
				}
				return feedRate(p.Get(field), scale)
			}
			rates := Rates{Input: rate(input), Output: rate(output), CacheRead: rate(read), CacheWrite: rate(write)}
			if rates.Validate() != nil || seen[key] {
				return
			}
			seen[key] = true
			q := Quote{Model: key, Provider: provider, Source: source, Rates: rates, Discounted: discount}
			if source == "openrouter" && !strings.Contains(id, ":") {
				if alias := m.Get("hugging_face_id").String(); repoID.MatchString(alias) {
					q.Alias = alias
				}
			}
			quotes = append(quotes, q)
		}
		switch source {
		case "openrouter":
			add(source, m.Get("pricing"), 1e6, "prompt", "completion", "input_cache_read", "input_cache_write", false)
		case "huggingface":
			for _, p := range m.Get("providers").Array() {
				if p.Get("status").String() == "live" {
					add(p.Get("provider").String(), p.Get("pricing"), 1, "input", "output", "input_cache_read", "input_cache_write", p.Get("is_free").Bool())
				}
			}
		case "deepinfra":
			add(source, m.Get("metadata.pricing"), 1, "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", m.Get("metadata.discount").Float() > 0)
		case "novita":
			p := m.Get("pricing")
			discount := false
			for _, k := range []string{"prompt", "completion"} {
				original := p.Get(k + ".origin_price_per_m_decimal")
				if original.Exists() && original.Float() > p.Get(k+".price_per_m_decimal").Float() {
					discount = true
				}
			}
			add(source, p, 1, "prompt.price_per_m_decimal", "completion.price_per_m_decimal", "input_cache_read.price_per_m_decimal", "input_cache_write.price_per_m_decimal", discount)
		case "artificialanalysis":
			add(source, m.Get("pricing"), 1, "price_1m_input_tokens", "price_1m_output_tokens", "", "", false)
		}
	}
	if len(quotes) == 0 {
		return nil, fmt.Errorf("no usable %s prices", source)
	}
	return quotes, nil
}
