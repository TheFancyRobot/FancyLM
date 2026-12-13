---
title: Track token costs per model
summary: Match local models to LiteLLM prices, override token rates and read estimated USD costs in responses and Activity.
category: guides
tags: [pricing, cost, usage, cache, litellm, streaming]
config_keys: [pricing, priceSync, store.path]
updated: 2026-12-13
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
Choose **Find LiteLLM prices** to preview matches and search the
[public list](https://github.com/BerriAI/litellm/blob/main/model_prices_and_context_window.json).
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
  providers: [deepinfra, novita]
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
3. Exact LiteLLM key, then the model name without publisher, GGUF packaging
   and quantization suffixes. Model sizes and versions stay distinct.
4. A single declared Hugging Face parent from local GGUF metadata or
   model card `base_model`. The router needs read access at `placement.path`
   for this step. A mount visible only to the engine won't work.

Omit `providers` to leave competing providers for review. Otherwise the
first preferred provider with a unique candidate breaks ties. Similar
fine-tune names alone only produce suggestions. Unconfirmed suggestions
carry no cost. Check the matched key, confidence and last sync in settings.

Matching or an explicit link enables background refresh. FancyLM downloads
the list when due at startup, then daily by default. `intervalHours` accepts
1–8760 hours or zero for daily. `GET /api/pricing/litellm` reuses prices for
an hour. Model IDs, paths and searches stay local. An outage keeps the last
saved list and retries hourly. Without a saved list, linked models wait for
the first successful sync. The database stores links and the latest list.

LiteLLM rates estimate equivalent API spend and exclude local power and
hardware costs.

Rates apply to new requests. Blank cache rates inherit input. Zero means free.
With the example above, 70 ordinary input tokens, 20 cache reads, 10 cache
writes and 5 output tokens cost $0.00022. Reasoning is part of output.
These estimates exclude tiers, discounts, tools, non-token fees and
different cache lifetimes.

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
