// Package pricing calculates flat USD token costs at the rates in effect
// when a request starts. A missing price is different from a free model.
package pricing

import (
	"fmt"
	"math"
	"strconv"
)

// Rates are USD per million tokens. Omitted cache rates inherit Input.
type Rates struct {
	Input      *float64 `yaml:"input" json:"input"`
	Output     *float64 `yaml:"output" json:"output"`
	CacheRead  *float64 `yaml:"cacheRead,omitempty" json:"cacheRead,omitempty"`
	CacheWrite *float64 `yaml:"cacheWrite,omitempty" json:"cacheWrite,omitempty"`
}

func (r Rates) Validate() error {
	if r.Input == nil || r.Output == nil {
		return fmt.Errorf("input and output prices are required")
	}
	for _, v := range []*float64{r.Input, r.Output, r.CacheRead, r.CacheWrite} {
		if v != nil && (math.IsNaN(*v) || *v < 0 || *v > 1e6 || *v != math.Round(*v*1e6)/1e6) {
			return fmt.Errorf("use USD per million tokens between 0 and 1000000 with at most six decimal places")
		}
	}
	return nil
}

// Amount is an integer number of trillionths of a dollar in storage and a
// decimal dollar amount on the wire. One microdollar per million is one unit.
type Amount int64

func (a Amount) String() string               { return strconv.FormatFloat(float64(a)/1e12, 'f', -1, 64) }
func (a Amount) MarshalJSON() ([]byte, error) { return []byte(a.String()), nil }

func (r Rates) Cost(input, output, read, write int) *Amount {
	if input < 0 || output < 0 || read < 0 || write < 0 || read > input || write > input-read || r.Input == nil || r.Output == nil {
		return nil
	}
	var total int64
	counts := [4]int{input - read - write, output, read, write}
	for i, rate := range []*float64{r.Input, r.Output, r.CacheRead, r.CacheWrite} {
		if rate == nil {
			rate = r.Input
		}
		n := int64(counts[i])
		price := int64(math.Round(*rate * 1e6))
		if price < 0 || (price > 0 && n > (math.MaxInt64-total)/price) {
			return nil
		}
		total += n * price
	}
	result := Amount(total)
	return &result
}
