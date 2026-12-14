---
title: Track token costs per model
summary: Match local models to median market prices, override token rates and read estimated USD costs in responses and Activity.
category: guides
tags: [pricing, cost, usage, cache, litellm, streaming]
config_keys: [pricing, priceSync, store.path]
updated: 2026-12-14
---

# Track token costs per model

Use the resolved model ID shown in Activity, including the peer prefix
where applicable. Aliases share the underlying model's rates. Prices are
USD per million tokens, with up to six decimal places.

```yaml
pricing:
  chat: {input: 2, output: 8, cacheRead: 0.5, cacheWrite: 3}
models:
  chat:
    cmd: llama-server -m /models/chat.gguf --port ${PORT}
```

For local models, open **Models → Local → Configure → Token pricing**.
Choose **Find market prices** to preview rates, sources and sync dates.
Choose **Follow** to track a provider or **Copy rates** for a fixed snapshot.
Save to apply. Clear **Custom rates** to resume a link or YAML pricing.
**Remove link** restores the configured mapping or matching policy.

## Automatic matching

Automatic matching is opt-in. This example enables it across the local
catalog and sets a specific price for one model.

```yaml
priceSync:
  enabled: true
  intervalHours: 24
  strategy: median
  huggingFace: false
  families:
    ling-3.2-air: openrouter::inclusionai/ling-3.2-air
  mappings:
    local/chat: deepinfra/Qwen/Qwen3.6-27B
models:
  local/chat:
    cmd: llama-server -m /models/chat.gguf --port ${PORT}
  "publisher/Qwen3.6-27B-GGUF:Q5_K_L":
    cmd: llama-server -m /models/qwen.gguf --port ${PORT}
```

FancyLM uses the first applicable rule.

1. Dashboard custom rates, then YAML `pricing`. Existing imports stay fixed.
2. Dashboard link, then `priceSync.mappings` by resolved ID. A missing
   provider key stays unpriced. Use mappings or manual rates for peers.
3. Approved `families` entries. Use a lowercase normalized name and the
   exact price key from the dashboard. This applies to quantizations,
   recognized tune suffixes and declared descendants. It overrides automatic
   pricing for that family. Only select equivalents you want to use.
4. Exact or normalized model identity. FancyLM removes the publisher,
   GGUF packaging and quantization suffixes while keeping sizes and versions.
5. A single declared parent from local GGUF metadata or model cards. The
   router needs read access at `placement.path`. Merges and ambiguous
   parents stop traversal. Similar names only produce unpriced suggestions.

### Market estimates

FancyLM reads LiteLLM, OpenRouter, Hugging Face Inference Providers,
DeepInfra and Novita. Set `FANCYLM_ARTIFICIAL_ANALYSIS_API_KEY` in the
router environment to include the Artificial Analysis free API.
`GET /api/pricing/market` returns the combined list. The original
`GET /api/pricing/litellm` keeps LiteLLM keys for existing clients.

- **median** is the default. Each provider gets one vote. Direct quotes take
  priority, followed by Hugging Face and LiteLLM. OpenRouter and Artificial
  Analysis aggregates fill gaps. Each token category uses its own median
  of reported prices. Even counts average the middle pair.
- **cheapest** selects one provider for equal input and output token volumes.
- **preferred** uses `providers: [deepinfra, novita]` in order when multiple
  providers qualify. Setting a list without a strategy preserves this behavior.
- **explicit** requires manual rates, links or family overrides.

Automatic selection excludes free, spot and identified promotional prices.
Expand the estimate in model settings to see contributing prices. A single
quote means only one eligible source was available. Market rates estimate
equivalent API spend and exclude local power and hardware.

### Privacy and refresh

Bulk pricing downloads send no local model names. Optional
`priceSync.huggingFace: true` sends unresolved repository names and parent
IDs to Hugging Face for lineage lookup. It works with Hugging Face cache
paths even when Docker workers alone can read the files. FancyLM follows
up to eight generations and stores confirmed relationships in SQLite.

Automatic matching and explicit links enable periodic refresh. The default
is daily. Set `intervalHours` to 1–8760 or zero for daily. Dashboard searches
reuse prices for one hour. An unavailable feed keeps its last saved quotes
and timestamps. Without saved quotes, a missing link stays unpriced.

Rates apply to new requests. Blank cache rates inherit input. Zero means free.
With the example above, 70 ordinary input tokens, 20 cache reads, 10 cache
writes and 5 output tokens cost $0.00022. Reasoning is part of output.
These estimates exclude tiers, discounts, tools, non-token fees and
different cache lifetimes.

## Client model discovery

`GET /v1/models` and `GET /models` publish resolved rates as decimal strings
in USD **per token** under `pricing.prompt`, `pricing.completion`,
`pricing.input_cache_read` and `pricing.input_cache_write`. For example, an
input rate of $2 per million appears as `"0.000002"`. Unpriced models omit
`pricing`. Aliases inherit the model's rates. Selectors and profile pins
omit pricing because the target can change.

In Oh My Pi, use `discovery.type: openai-models-list` for a direct FancyLM
connection. If you connect through LiteLLM, use `discovery.type: litellm`
to read that gateway's own rates. Run `omp models refresh <provider>`
after changing prices. If the client shows free, check the provider's
catalog for missing rates before assuming the cost is zero.

## Response costs

Successful JSON chat, completion, Responses, Messages, embedding and rerank
requests with sufficient usage include `usage.cost` in USD and the
`X-FancyLM-Response-Cost` header. If the provider supplies `usage.cost`,
FancyLM preserves it and writes its estimate to `usage.fancylm_cost`.

llama.cpp infill returns the estimate on the final array item.
For streams, read the usage event, including `response.usage` for Responses.
FancyLM requests usage on OpenAI-compatible completion streams unless
`stream_options.include_usage` is explicitly false. Missing counts, failed
requests and unpriced models have no estimate. An interrupted stream can
end before the provider sends usage. WebSockets and non-token media
endpoints are excluded.

## Keeping costs across reboots

**Activity → Estimated cost by model** shows accumulated estimates. Saved
rates and per-model totals survive restarts. For a full request history,
keep the SQLite file on persistent storage. Compose mounts its named
`state` volume at `/app`. Include this in a custom Compose catalog.

```yaml
store:
  path: /app/catalog.sqlite
```

Keep the same database path and volume. Removing the volume with
`docker compose down -v` deletes the history. Captures are optional.

Without `store.path`, FancyLM saves rates, priced request counts and costs
per model in the service user's settings database. Keep the same config
path and user config directory. Individual activity rows stay in memory
and expire on restart or pruning. Totals can therefore cover more requests
than the current log shows.

The activity API returns `cost` per priced row. `GET /api/metrics/stats`
returns `total_cost`, `priced_requests` and `model_costs`. Changing a rate
does not reprice past requests.
