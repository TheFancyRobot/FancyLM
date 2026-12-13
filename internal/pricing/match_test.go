package pricing

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPricing_Matching(t *testing.T) {
	idx := NewIndex([]Quote{
		{Model: "first/Qwen/Qwen3.6-27B", Rates: Rates{Input: new(2.0), Output: new(5.0)}},
		{Model: "second/qwen3.6-27b", Rates: Rates{Input: new(4.0), Output: new(9.0)}},
		{Model: "api/llama-3.1-8b-instruct", Rates: Rates{Input: new(0.5), Output: new(1.0)}},
	})
	for _, tc := range []struct{ id, base, source, key string }{
		{"second/qwen3.6-27b", "", "exact", "second/qwen3.6-27b"},
		{"bartowski/Qwen_Qwen3.6-27B-GGUF:Q5_K_L", "", "normalized", "first/Qwen/Qwen3.6-27B"},
		{"local/Qwen3.6-27B-UD-Q4_K_XL-256K", "", "normalized", "first/Qwen/Qwen3.6-27B"},
		{"local/Qwen3.6-27B-i1-IQ3_M-2GPU", "", "normalized", "first/Qwen/Qwen3.6-27B"},
		{"publisher/LLAMA-3.1-8b-instruct-Q4_K_M-00001-of-00003.gguf", "", "normalized", "api/llama-3.1-8b-instruct"},
		{"local/tuned", "org/Qwen3.6-27B", "base", "first/Qwen/Qwen3.6-27B"},
		{"local/qwen3.6-27b-uncensored-GGUF:Q4_K_M", "", "suggested", ""},
		{"local/qwen3.6-coder-27b", "", "suggested", ""},
		{"local/qwen3.6-27b:free", "", "unpriced", ""},
		{"local/qwen3.6-72b", "", "unpriced", ""},
		{"local/qwen3.8-27b", "", "unpriced", ""},
		{"local/llama-3.1-8b", "", "suggested", ""},
	} {
		t.Run(tc.id, func(t *testing.T) {
			var parents []string
			if tc.base != "" {
				parents = []string{tc.base}
			}
			match := idx.Match(tc.id, parents, SyncConfig{Providers: []string{"first"}})
			require.Equal(t, tc.source, match.Source)
			require.Equal(t, tc.key, match.Model)
			require.Equal(t, tc.key != "", match.Rates != nil)
		})
	}
	ambiguous := idx.Match("unsloth/Qwen3.6-27B-GGUF:UD-Q4_K_XL", nil, SyncConfig{Strategy: "explicit"})
	require.Equal(t, "suggested", ambiguous.Source)
	require.Len(t, ambiguous.Suggestions, 2)
	require.Nil(t, ambiguous.Rates)
	require.Nil(t, idx.Lookup("missing/qwen3.6-27b").Rates)
}

func TestPricing_BaseMetadata(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ header, want string }{
		{"base_model: org/Base-3.5", "org/Base-3.5"},
		{"base_model: [org/Base]", "org/Base"},
		{"base_model: [org/Base, org/Other]", ""},
		{"base_model: org/Base\nbase_model_relation: merge", ""},
		{"base_model: https://other.example/org/Base", ""},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("---\n"+tc.header+"\n---\n"), 0600))
		require.Equal(t, tc.want, BaseModel(dir))
	}
	for _, tc := range []struct {
		count     uint32
		url, want string
	}{
		{1, "https://huggingface.co/org/Base", "org/Base"},
		{2, "https://huggingface.co/org/Base", ""},
		{1, "https://huggingface.co.example.com/org/Base", ""},
	} {
		var b bytes.Buffer
		write := func(v any) { require.NoError(t, binary.Write(&b, binary.LittleEndian, v)) }
		str := func(v string) { write(uint64(len(v))); b.WriteString(v) }
		b.WriteString("GGUF")
		write(uint32(3))
		write(uint64(0))
		write(uint64(4))
		str("tokenizer.ggml.model")
		write(uint32(8))
		str("llama")
		str("general.tags")
		write(uint32(9))
		write(uint32(8))
		write(uint64(1))
		str("tag")
		str("general.base_model.count")
		write(uint32(4))
		write(tc.count)
		str("general.base_model.0.repo_url")
		write(uint32(8))
		str(tc.url)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("---\nbase_model: fallback/Single\n---\n"), 0600))
		path := filepath.Join(dir, "model.gguf")
		require.NoError(t, os.WriteFile(path, b.Bytes(), 0600))
		require.Equal(t, tc.want, BaseModel(path))
		truncated, _ := ggufBase(bytes.NewReader(b.Bytes()[:b.Len()-1]))
		require.Empty(t, truncated)
	}
}

func TestPricing_LocalParentsAreArtifactSpecific(t *testing.T) {
	paths := map[string]string{"org/child:Q8_0": ""}
	for id, parent := range map[string]string{"org/child:Q4_K_M": "org/first", "org/child:Q5_K_M": "org/second"} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("---\nbase_model: "+parent+"\n---\n"), 0600))
		paths[id] = dir
	}
	local := NewLineage(nil, paths)
	require.Equal(t, []string{"org/first"}, local.Chain("org/child:Q4_K_M"))
	require.Equal(t, []string{"org/second"}, local.Chain("org/child:Q5_K_M"))
	require.Empty(t, local.Chain("org/child:Q8_0"))
	shared := NewLineage(map[string]string{"org/child": "org/confirmed"}, paths)
	require.Equal(t, []string{"org/confirmed"}, shared.Chain("org/child:Q8_0"))
}
