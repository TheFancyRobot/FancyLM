package pricing

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPricing_Market(t *testing.T) {
	quote := func(provider, source string, input, output float64) Quote {
		return Quote{Model: source + "::" + provider + "/chat-8b", Provider: provider, Source: source, Rates: Rates{Input: new(input), Output: new(output)}}
	}
	first := quote("deepinfra", "deepinfra", 2, 10)
	second := quote("other", "litellm", 4, 2)
	second.Rates.CacheRead = new(0.5)
	first.Rates.CacheWrite = new(2.0)
	discounted := quote("discount", "deepinfra", 1, 1)
	discounted.Discounted = true
	rows := []Quote{first, second, discounted, quote("deepinfra", "litellm", 12, 34), quote("DeepInfra", "huggingface", 3, 9), quote("openrouter", "openrouter", 4, 3), quote("free", "litellm", 0, 0), quote("test-promo", "litellm", 0.01, 1), quote("test-spot", "litellm", 1, 1)}
	idx := NewIndex(rows)
	id := "local/chat-8B-GGUF:Q5_K_M"
	m := idx.Match(id, nil, SyncConfig{})
	require.Equal(t, "median", m.Method)
	require.Equal(t, []Quote{first, second}, m.Contributors)
	require.Equal(t, &Rates{Input: new(3.0), Output: new(6.0), CacheRead: new(0.5), CacheWrite: new(2.0)}, m.Rates)
	require.Equal(t, second.Model, idx.Match(id, nil, SyncConfig{Strategy: "cheapest"}).Model)
	expensive, cheap := quote("vendor", "litellm", 6, 6), quote("vendor", "litellm", 1, 1)
	expensive.Model, cheap.Model = "vendor/region-a/chat-8b", "vendor/region-b/chat-8b"
	for _, ordered := range [][]Quote{{expensive, cheap}, {cheap, expensive}} {
		require.Equal(t, cheap.Model, NewIndex(ordered).Match(id, nil, SyncConfig{Strategy: "cheapest"}).Model)
	}
	require.Equal(t, first.Model, idx.Match(id, nil, SyncConfig{Providers: []string{"deepinfra"}}).Model)
	together := quote("together", "huggingface", 3, 7)
	aliases := NewIndex([]Quote{first, quote("together_ai", "litellm", 5, 8), together})
	require.Equal(t, together.Model, aliases.Match(id, nil, SyncConfig{Providers: []string{"together_ai", "deepinfra"}}).Model)
	require.Equal(t, first.Model, aliases.Match(id, nil, SyncConfig{Providers: []string{"deep-infra", "together"}}).Model)
	require.Nil(t, idx.Match(id, nil, SyncConfig{Strategy: "explicit"}).Rates)
	require.NotNil(t, idx.Lookup(discounted.Model).Rates)
	require.Equal(t, 0.000001, *median([]float64{0, 0.000001}))
	require.Equal(t, 4.0, *median([]float64{6, 1, 4}))
	require.Nil(t, median(nil))
	require.NoError(t, m.Rates.Validate())
	require.Error(t, SyncConfig{Strategy: "unknown"}.Validate())
	require.Error(t, SyncConfig{Strategy: "preferred"}.Validate())
	require.Error(t, SyncConfig{Families: map[string]string{"": first.Model}}.Validate())
}

func TestPricing_FamiliesAndVariants(t *testing.T) {
	q := Quote{Model: "provider/chat-8b", Rates: Rates{Input: new(1.0), Output: new(1.0)}}
	idx := NewIndex([]Quote{q})
	cfg := SyncConfig{Families: map[string]string{"chat-8b": q.Model}}
	for _, id := range []string{"author/Chat-8B-GGUF:Q5_K_M", "local/Chat-8B-Uncensored-Q4_K_M", "local/chat-8b-abliterated-i1-IQ3_M-2GPU"} {
		require.Equal(t, "equivalent", idx.Match(id, nil, cfg).Source)
	}
	require.Nil(t, idx.Match("chat-80b", nil, cfg).Rates)
	require.Equal(t, "equivalent", idx.Match("local/tuned", []string{"org/chat-8b"}, cfg).Source)
	require.Nil(t, idx.Match("local/Chat-8B-Uncensored-Q4_K_M", nil, SyncConfig{}).Rates)
	cfg.Families["chat-8b"] = "removed"
	require.Equal(t, "missing", idx.Match("chat-8b", nil, cfg).Source)
	require.False(t, compatibleVariants("qwen3.8-flash-next", "qwen3.8-omni-flash"))
	require.False(t, compatibleVariants("qwen3.8-flash-next", "qwen3.8-max"))
	require.True(t, compatibleVariants("qwen3.8-flash-next", "qwen3.8-flash"))
}

func TestPricing_FeedUnits(t *testing.T) {
	for _, tc := range []struct{ source, row string }{
		{"openrouter", `{"id":"org/x","hugging_face_id":"org/Variant","pricing":{"prompt":"0.000002","completion":"0.000004","input_cache_read":"0.0000005"}}`},
		{"deepinfra", `{"id":"org/x","metadata":{"pricing":{"input_tokens":2,"output_tokens":4,"cache_read_tokens":0.5}}}`},
		{"huggingface", `{"id":"org/x","providers":[{"status":"live","provider":"vendor","pricing":{"input":2,"output":4,"input_cache_read":0.5}},{"status":"offline","provider":"old","pricing":{"input":1,"output":1}}]}`},
		{"novita", `{"id":"org/x","pricing":{"prompt":{"price_per_m_decimal":"2"},"completion":{"price_per_m_decimal":"4"},"input_cache_read":{"price_per_m_decimal":"0.5"}}}`},
		{"artificialanalysis", `{"slug":"x","pricing":{"price_1m_input_tokens":2,"price_1m_output_tokens":4}}`},
	} {
		t.Run(tc.source, func(t *testing.T) {
			rows, err := decodeFeed(tc.source, strings.NewReader(`{"data":[{},`+tc.row+`]}`))
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, 2.0, *rows[0].Rates.Input)
			require.Equal(t, 4.0, *rows[0].Rates.Output)
			if tc.source != "artificialanalysis" {
				require.Equal(t, 0.5, *rows[0].Rates.CacheRead)
			}
			if tc.source == "openrouter" {
				require.NotNil(t, NewIndex(rows).Match("org/variant", nil, SyncConfig{}).Rates)
			}
		})
	}
	_, err := decodeFeed("openrouter", strings.NewReader(`{"data":[{"id":"bad","pricing":{"prompt":"invalid","completion":1}}]}`))
	require.Error(t, err)
}

func TestPricing_NonArrayFeed(t *testing.T) {
	const quote = `{"id":"test","metadata":{"pricing":{"input_tokens":1,"output_tokens":2}}}`
	_, err := decodeFeed("deepinfra", strings.NewReader(`{"data":`+quote+`}`))
	require.Error(t, err)
	rows, err := decodeFeed("deepinfra", strings.NewReader(`{"data":[`+quote+`]}`))
	require.NoError(t, err)
	require.Len(t, rows, 1)
}

func TestPricing_FeedOutage(t *testing.T) {
	old := Snapshot{SyncedAt: time.Now().Add(-48 * time.Hour), Quotes: []Quote{{Model: "legacy", Rates: Rates{Input: new(1.0), Output: new(3.0)}}}}
	snap, err := fetchFeeds(t.Context(), old, "", func(_ context.Context, url, key string) (io.ReadCloser, error) {
		if key != "" || url == publicFeeds["artificialanalysis"] {
			t.Error("unexpected credentials or request")
		}
		if url == publicFeeds["deepinfra"] {
			return io.NopCloser(strings.NewReader(`{"data":[{"id":"test","metadata":{"pricing":{"input_tokens":1,"output_tokens":2}}}]}`)), nil
		}
		return nil, errors.New("offline")
	})
	require.NoError(t, err)
	require.Contains(t, snap.Failed, "litellm")
	require.Len(t, snap.Quotes, 2)
	require.Equal(t, old.SyncedAt, NewIndex(snap.Quotes).Lookup("legacy").Contributors[0].SyncedAt)
}

func TestPricing_RecursiveLineage(t *testing.T) {
	const id = "publisher/child-GGUF:Q5_K_M"
	paths := map[string]string{id: "", "local/private": ""}
	l := NewLineage(nil, paths)
	calls := 0
	l.fetch = func(ctx context.Context, repo string) (string, bool) {
		calls++
		switch repo {
		case "publisher/child-GGUF":
			return "other/tuned", true
		case "other/tuned":
			return "org/base", true
		}
		t.Fatalf("unexpected lookup %q", repo)
		return "", false
	}
	idx := NewIndex([]Quote{{Model: "vendor/base", Rates: Rates{Input: new(1.0), Output: new(2.0)}}})
	l.Resolve(t.Context(), []string{id, "local/private"}, idx)
	require.Equal(t, 2, calls)
	saved := NewLineage(l.Parents, paths)
	saved.fetch = l.fetch
	saved.Resolve(t.Context(), []string{id}, idx)
	require.Equal(t, 2, calls)
	require.Equal(t, []string{"other/tuned", "org/base"}, saved.Chain(id))
	require.Equal(t, "base", idx.Match(id, saved.Chain(id), SyncConfig{}).Source)
	saved.Parents["other/tuned"] = "publisher/child-GGUF"
	require.Len(t, saved.Chain(id), 1)
	for _, tc := range []struct {
		input string
		known bool
	}{
		{`{"base_model":["a/b","x/y"]}`, true},
		{`{"base_model":"a/b","base_model_relation":"merge"}`, true},
		{`{"base_model":"https://bad.example/x"}`, false},
	} {
		parent, known := cardParent(gjson.Parse(tc.input))
		require.Empty(t, parent)
		require.Equal(t, tc.known, known, tc.input)
	}
}
