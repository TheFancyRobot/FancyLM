---
title: Track token costs per model
summary: Set input, output and cache rates, import LiteLLM base prices and read estimated USD costs in responses and Activity.
category: guides
tags: [pricing, cost, usage, cache, litellm, streaming]
config_keys: [pricing, store.path]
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
Enter custom rates or select **Import from LiteLLM** and search the
[public price list](https://github.com/BerriAI/litellm/blob/main/model_prices_and_context_window.json).
`GET /api/pricing/litellm` fetches the list on demand and caches it for an hour.
Search stays in the browser. Review the base rates and save a snapshot.
Import again to refresh. Uncheck **Custom rates** and save to restore YAML.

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
