---
title: Dashboard API and model settings
summary: Inspect the catalog, change model overrides, manage engine images and check which worker served a request.
category: guides
tags: [api, dashboard, aliases, models, placement, engines, settings, reload, pricing]
config_keys: [aliases, models.*.placement, gpuPlacement, store.path]
updated: 2026-12-19
---

# Dashboard API and model settings

Use the dashboard listener, including any reverse proxy prefix. Supply the
configured API credentials. The management routes start at `/api`. Only
client inference and discovery use the OpenAI-compatible `/v1` prefix.

## Inspect before changing anything

```sh
base=http://127.0.0.1:8080
curl -fsS "$base/health"
curl -fsS "$base/v1/models" | jq '.data[] | {id, name, pricing}'
curl -fsS "$base/api/placement" | jq '.models'
curl -fsS "$base/api/engines" | jq '.engines'
```

Use the stable model ID in each path. URL-encode special characters.
`GET /running` lists local workers. A catalog entry can be unloaded.
`GET /api/placement/events` streams placement snapshots. `GET /api/events`
includes model changes, pause state and in-flight requests. An empty
in-flight snapshot can omit `requests`.

## Choose the right update

| Endpoint | Behavior |
| --- | --- |
| `GET /api/aliases`, `PUT /api/aliases` | List stable names, YAML defaults and target choices, or change one mapping while models are serving. |
| `GET /api/model-library`, `PUT /api/model-library` | Inspect directories or save and scan the server's catalog. |
| `GET /api/models/configuration/{model}` | Read effective settings, saved overrides and editor availability. |
| `PUT /api/models/configuration/{model}` | Replace the dedicated overrides. Preserve the fields you still want. Save with local workers unloaded. |
| `GET /api/models/settings/{model}` | Inspect thinking-tag settings, configured rates, price matches and mappings. |
| `PUT /api/models/settings/{model}` | Supply both `label` and `seconds`. Optional fields include `engine`, `polystrata`, `pricing`, `priceMapping` and `suppressThinkingTags`. |
| `PUT /api/models/idle-timeout/{model}` | Change only the timeout. Zero disables expiry. Null restores inheritance. |
| `GET /api/profiles`, `PUT /api/profiles/active` | Inspect routing profiles or select the active profile. |

Read `GET /api/aliases` before editing. The `aliases` map contains active
mappings, `defaults` contains YAML mappings and `targets` lists choices.
To reassign an alias, send its current mapping and its replacement together.
Omit `before` to create or `after` to delete. If a mapping changed since
you read it, the server returns 409. Fetch the latest list before retrying.

```sh
curl -fsS -X PUT "$base/api/aliases" -H 'Content-Type: application/json' \
  -d '{"before":{"name":"fancylm:text:large","target":"chat"},"after":{"name":"fancylm:text:large","target":"office/qwen"}}'
```

For a managed model named `chat`, the following replaces its dedicated
overrides with a 32K context. Check existing overrides first. An empty
`overrides` object clears the dedicated overrides. Advanced YAML remains
unchanged unless you explicitly send `updateAdvanced: true` with the editor key.

```sh
curl -fsS "$base/api/models/configuration/chat"
curl -fsS -X PUT "$base/api/models/configuration/chat" \
  -H 'Content-Type: application/json' -d '{"overrides":{"context":32768}}'
```

For engine selection, use names from `engineOptions` in the placement
snapshot. An empty engine string restores the configured behavior. A pin
takes effect on the next launch. Compare the running `engine` to
`engineOverride` before diagnosing a mismatch.
For models with `splitEngine` set to `xolotl` or `polystrata`, the shared
`polystrata` settings object accepts `gpuCount`, `minGpuCount` and `vramMiB`.
Send `null` to restore the configured split.

## Engine management

Read `GET /api/engines` before posting `pull` or `remove` to the same path.
Send `action`, `name` and the returned `imageID` in JSON. A changed image
requires a refresh. Tag removal needs the editor key. `GET /api/polystrata`
reports runtime and model preparation status. POST actions include
`install`, `update`, `prepare`, `enable`, `disable` and `remove`. Use the
model ID for model actions. Poll for `busy`, `stage` and `failure`. Both
endpoints share a setup job. Cancel it with `{"action":"cancel"}`.

Use same-origin JSON requests and supply `X-FancyLM-Model-Editor-Key` when
the router requires it. A 403 can indicate an origin, content type or key
problem. A 409 can indicate a busy catalog, an active job or stale image
data. Refresh before retrying. See [engine setup](../routing/gpu-placement.md).

## Monitor and stop work

Use `GET /api/metrics/activity` for completed requests and costs,
`GET /api/metrics/stats` for aggregates and `GET /api/performance` for
hardware monitoring. `GET /api/version` identifies the running build.
`POST /api/inflight/{id}/cancel` targets a single request.
`POST /api/models/pause` unloads workers and can interrupt active requests.
For a graceful restart, wait for active and queued requests to finish first.
`POST /api/models/resume` allows local inference again.
