package usage

import (
	"time"

	"github.com/TheFancyRobot/FancyLM/internal/hint"
	"github.com/tidwall/gjson"
)

// Meter retains the parser's cumulative counts across SSE events. Counting
// only the final event would drop the prompt from Anthropic message_start.
type Meter struct {
	parser                 usageParser
	input, output, invalid bool
}

func NewMeter(upstream hint.Upstream, path string, start time.Time) *Meter {
	return &Meter{parser: extractorFor(upstream).newParser(path, start)}
}

// Add returns normalized usage only when the upstream supplied enough counts
// to price this event. Missing token counts must not turn into free requests.
func (m *Meter) Add(ev gjson.Result, inputOnly bool) (Usage, bool) {
	m.parser.event(ev)
	reported := false
	check := func(value gjson.Result) bool {
		if !value.Exists() || value.Type == gjson.Null {
			return false
		}
		if value.Type != gjson.Number || value.Int() < 0 || value.Float() != float64(value.Int()) || value.Int() > 1<<40 {
			m.invalid = true
		}
		return true
	}
	for _, path := range []string{"usage", "response.usage", "message.usage"} {
		b := ev.Get(path)
		if !b.IsObject() {
			continue
		}
		if check(b.Get("input_tokens")) || check(b.Get("prompt_tokens")) {
			m.input = true
			reported = true
		}
		if check(b.Get("output_tokens")) || check(b.Get("completion_tokens")) {
			m.output = true
			reported = true
		}
		for _, key := range []string{
			"cache_read_input_tokens", "cache_creation_input_tokens",
			"prompt_tokens_details.cached_tokens", "input_tokens_details.cached_tokens", "input_token_details.cached_tokens",
			"prompt_tokens_details.cache_write_tokens", "input_tokens_details.cache_write_tokens",
		} {
			check(b.Get(key))
		}
	}
	if b := ev.Get("timings"); b.IsObject() {
		if check(b.Get("prompt_n")) {
			m.input = true
			reported = true
		}
		if check(b.Get("predicted_n")) {
			m.output = true
			reported = true
		}
		check(b.Get("cache_n"))
	}
	if !reported || !m.input || (!m.output && !inputOnly) || m.invalid || ev.Get("type").String() == "message_start" {
		return Usage{}, false
	}
	u := m.parser.usage()
	return u, u.Found
}
