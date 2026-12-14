package server

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/TheFancyRobot/FancyLM/internal/hint"
	"github.com/TheFancyRobot/FancyLM/internal/pricing"
	"github.com/TheFancyRobot/FancyLM/internal/server/usage"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Ask OpenAI-compatible streams for their usage event unless the caller
// explicitly opted out. Never send rates or local cost metadata upstream.
func includeStreamUsage(r *http.Request, path string) error {
	if !strings.HasSuffix(path, "/completions") || r.Body == nil || r.Header.Get("Content-Encoding") != "" {
		return nil
	}
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		return err
	}
	if gjson.GetBytes(body, "stream").Type == gjson.True && !gjson.GetBytes(body, "stream_options.include_usage").Exists() && gjson.ValidBytes(body) {
		if updated, err := sjson.SetBytes(body, "stream_options.include_usage", true); err == nil {
			body = updated
			r.ContentLength = int64(len(body))
			r.Header.Set("Content-Length", strconv.Itoa(len(body)))
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return nil
}

// priceWriter buffers a single JSON document or one SSE line. A partial
// network write is not an event boundary. Forward complete lines immediately.
type priceWriter struct {
	*responseBodyCopier
	rates            pricing.Rates
	hint             *hint.Request
	meter            *usage.Meter
	path             string
	inputOnly        bool
	buffered, stream bool
	pending          bytes.Buffer
}

func (w *priceWriter) WriteHeader(code int) {
	if w.WroteHeader() {
		return
	}
	if code == http.StatusOK {
		media, _, _ := mime.ParseMediaType(w.Header().Get("Content-Type"))
		encoding := w.Header().Get("Content-Encoding")
		if encoding == "" || encoding == "identity" {
			w.stream = media == "text/event-stream"
			w.buffered = media == "application/json" || strings.HasSuffix(media, "+json") || media == ""
			if w.stream || w.buffered {
				w.Header().Del("Content-Length")
				w.Header().Del("ETag")
				w.Header().Del("Content-MD5")
				w.Header().Del("X-FancyLM-Response-Cost")
			}
		}
	}
	if !w.buffered {
		w.responseBodyCopier.WriteHeader(code)
	}
}

func (w *priceWriter) WroteHeader() bool { return w.buffered || w.responseBodyCopier.WroteHeader() }

func (w *priceWriter) Flush() {
	if !w.WroteHeader() {
		w.WriteHeader(http.StatusOK)
	}
	if !w.buffered {
		w.responseBodyCopier.Flush()
	}
}

func (w *priceWriter) Write(b []byte) (int, error) {
	if !w.WroteHeader() {
		w.WriteHeader(http.StatusOK)
	}
	if w.buffered {
		return w.pending.Write(b)
	}
	if !w.stream {
		return w.responseBodyCopier.Write(b)
	}
	written := 0
	for len(b) > 0 {
		end := bytes.IndexByte(b, '\n')
		if end < 0 {
			w.pending.Write(b)
			return written + len(b), nil
		}
		line := b[:end+1]
		if w.pending.Len() != 0 {
			w.pending.Write(line)
			line = w.pending.Bytes()
		}
		if _, err := w.responseBodyCopier.Write(w.eventLine(line)); err != nil {
			return written, err
		}
		w.pending.Reset()
		b = b[end+1:]
		written += end + 1
	}
	return written, nil
}

func (w *priceWriter) eventLine(line []byte) []byte {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return line
	}
	data := bytes.TrimSpace(line[5:])
	// Ordinary text deltas have no counters. Leave those bytes untouched
	// and wait for usage before choosing the upstream parser on cold starts.
	if !bytes.Contains(data, []byte(`"usage"`)) && !bytes.Contains(data, []byte(`"timings"`)) {
		return line
	}
	updated := w.enrich(data)
	if bytes.Equal(updated, data) {
		return line
	}
	offset := bytes.Index(line[5:], data) + 5
	return bytes.Join([][]byte{line[:offset], updated, line[offset+len(data):]}, nil)
}

func (w *priceWriter) enrich(data []byte) []byte {
	if !gjson.ValidBytes(data) {
		return data
	}
	ev := gjson.ParseBytes(data)
	prefix := ""
	// llama.cpp returns /infill as an array with the counters on its last item.
	if w.path == "/infill" && ev.IsArray() {
		parts := ev.Array()
		if len(parts) == 0 {
			return data
		}
		ev = parts[len(parts)-1]
		prefix = strconv.Itoa(len(parts)-1) + "."
	}
	if !ev.IsObject() {
		return data
	}
	if w.meter == nil {
		w.meter = usage.NewMeter(w.hint.Upstream, w.path, w.StartTime())
	}
	u, ok := w.meter.Add(ev, w.inputOnly)
	if !ok {
		return data
	}
	t := u.Tokens
	cost := w.rates.Cost(t.InputTokens, t.OutputTokens, max(0, t.CachedTokens), t.CacheWriteTokens)
	if cost == nil {
		return data
	}
	w.cost = cost
	key := "usage"
	if ev.Get("response.usage").IsObject() {
		key = "response.usage"
	}
	// A provider may report its own billed amount. Keep it alongside the estimate.
	field := key + ".cost"
	if ev.Get(field).Exists() {
		field = key + ".fancylm_cost"
	}
	updated, err := sjson.SetRawBytes(data, prefix+field, []byte(cost.String()))
	if err != nil {
		return data
	}
	return updated
}

func (w *priceWriter) finish() {
	if w.buffered {
		data := w.enrich(w.pending.Bytes())
		if w.cost != nil {
			if w.Header().Get("Content-Type") == "" {
				w.Header().Set("Content-Type", "application/json")
			}
			w.Header().Set("X-FancyLM-Response-Cost", w.cost.String())
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.responseBodyCopier.WriteHeader(http.StatusOK)
		_, _ = w.responseBodyCopier.Write(data)
	} else if w.pending.Len() > 0 {
		_, _ = w.responseBodyCopier.Write(w.eventLine(w.pending.Bytes()))
	}
}

// OpenAI-compatible discovery clients such as Oh My Pi use OpenRouter's
// decimal USD per token. Reuse the request meter's cache defaults and rounding.
func (s *Server) catalogPricing(id string) map[string]any {
	book := &s.metrics.prices
	rates := book.resolve(s.cfg, id, book.selection(id)).Rates
	if rates == nil || rates.Input == nil || rates.Output == nil {
		return nil
	}
	return map[string]any{
		"prompt":            rates.Cost(1, 0, 0, 0).String(),
		"completion":        rates.Cost(0, 1, 0, 0).String(),
		"input_cache_read":  rates.Cost(1, 0, 1, 0).String(),
		"input_cache_write": rates.Cost(1, 0, 0, 1).String(),
	}
}
