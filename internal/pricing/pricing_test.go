package pricing

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPricing_AmountJSON(t *testing.T) {
	for raw, want := range map[string]Amount{"0": 0, "0.00022": 220000000, "1": 1000000000000, "1e-12": 1, "9223372.036854775807": math.MaxInt64} {
		var got Amount
		require.NoError(t, json.Unmarshal([]byte(raw), &got), raw)
		require.Equal(t, want, got)
		data, err := json.Marshal(got)
		require.NoError(t, err)
		var back Amount
		require.NoError(t, json.Unmarshal(data, &back))
		require.Equal(t, want, back)
	}
	for _, raw := range []string{"-1", "0.0000000000001", "1e-13", "9223372.036854775808", "1e999999", "null", `"0.1"`} {
		var got Amount
		require.Error(t, json.Unmarshal([]byte(raw), &got), raw)
	}
}

func TestPricing_Rates(t *testing.T) {
	r := Rates{Input: new(2.0), Output: new(8.0), CacheRead: new(0.5), CacheWrite: new(3.0)}
	require.NoError(t, r.Validate())
	require.Equal(t, "0.00022", r.Cost(100, 5, 20, 10).String())
	require.Nil(t, r.Cost(10, 3, 8, 4))
	require.Nil(t, r.Cost(10, 3, 8, -1))
	require.Nil(t, r.Cost(math.MaxInt, math.MaxInt, 0, 0))
	r.CacheWrite, r.CacheRead = nil, nil
	require.Equal(t, "0.00024", r.Cost(100, 5, 20, 10).String())
	r.Input = new(0.0)
	require.Equal(t, "0", r.Cost(10, 0, 5, 5).String())
	for _, v := range []float64{-1, math.Inf(1), math.NaN(), 0.0000001} {
		r.Output = &v
		require.Error(t, r.Validate())
	}
	require.Error(t, Rates{}.Validate())
}

func TestPricing_LiteLLMNegativeBeforeRounding(t *testing.T) {
	rows, err := decodeCatalog(strings.NewReader(`{
 "negative":{"mode":"chat","input_cost_per_token":-4e-13,"output_cost_per_token":1e-6},
 "negative-cache":{"mode":"chat","input_cost_per_token":1e-6,"output_cost_per_token":1e-6,"cache_read_input_token_cost":-4e-13},
 "zero":{"mode":"chat","input_cost_per_token":0,"output_cost_per_token":1e-6}
 }`))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "zero", rows[0].Model)
}

func TestPricing_LiteLLM(t *testing.T) {
	list, err := decodeCatalog(strings.NewReader(`{
 "bad":{"mode":"chat","input_cost_per_token":-1,"output_cost_per_token":0},
 "missing":{"mode":"chat","input_cost_per_token":0},
 "embed":{"mode":"embedding","input_cost_per_token":1e-7},
 "chat":{"mode":"chat","input_cost_per_token":0.000002,"output_cost_per_token":8e-6,
 "cache_read_input_token_cost":5e-7,"cache_creation_input_token_cost":3e-6}
 }`))
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, "chat", list[0].Model)
	require.Equal(t, "0.00022", list[0].Rates.Cost(100, 5, 20, 10).String())
	require.Equal(t, "0.0000001", list[1].Rates.Cost(1, 0, 0, 0).String())
	for _, bad := range []string{"{}", "not json", "[]"} {
		_, err := decodeCatalog(strings.NewReader(bad))
		require.Error(t, err)
	}
}
