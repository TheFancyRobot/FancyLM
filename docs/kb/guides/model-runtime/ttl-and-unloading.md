---
title: Automatic model unloading with ttl
summary: How ttl, globalTTL, unloadTimeout and Docker cmdStop interact, plus how to unload on demand or pause inference.
category: guides
tags: [ttl, unload, vram, memory, idle, docker, container, cmd-stop, pause, resume, gaming]
config_keys: [globalTTL, unloadTimeout, models.*.ttl, models.*.unloadTimeout, models.*.cmdStop, models.*.compat.ignoreWebsockets]
updated: 2026-12-14
---

# Automatic model unloading with ttl

By default FancyLM unloads local models after 300 seconds (5 minutes) of inactivity.
The idle period begins when a worker is ready and starts again when its last active request finishes.
GET and HEAD requests to `/upstream/<model>/metrics` and to the PolyStrata or Xolotl
`/upstream/<model>/mcp` status endpoint leave the idle timer alone.
These polls can query a ready worker and return HTTP 409 while the worker is unloaded.

A managed `placement` worker uses FancyLM's own stop mechanism. Omit
`cmdStop` for this mode. Under memory pressure the placement scheduler can
reclaim an idle worker before its timeout, even if TTL expiry is disabled.
See [capacity and queues](../routing/capacity-and-queues.md).

## Configure the idle timeout

```yaml
# default idle period in seconds
globalTTL: 300

models:
  qwen-coder:
    ttl: 300      # unload after 5 minutes idle
    cmd: llama-server --port ${PORT} -m /models/qwen.gguf
```

`models.*.ttl` values and what they mean:

| value | behaviour |
| --- | --- |
| `-1` (default) | inherit the global idle timeout |
| `0` | disable idle unloading for this model |
| `> 0` | unload after this many seconds of inactivity |

In **Settings → Inference**, set **Default idle timeout (seconds)** to override
`globalTTL`. Enter `0` to disable idle unloading for models that inherit it.
An explicit model `ttl` takes precedence over the global setting.

To override one model's timeout, open **Models → Local → Configure**. Clear either
timeout field and save to restore its configured value. Changes apply to the
current idle period and survive a restart. A shorter timeout can unload an
already idle worker on the next check. With idle unloading disabled, a manual
unload or a model swap can still stop the worker.

Websocket traffic is not a request here when `compat.ignoreWebsockets` is on,
which it always is for ComfyUI, so a long render you watch over its websocket
counts as idle and can be unloaded. Use a longer `ttl`; see
`guides/upstreams/comfyui`.

## `unloadTimeout` is a different thing

`ttl` decides *when* to unload. `unloadTimeout` decides *how long to wait* for
the process to exit once unloading starts.

```yaml
unloadTimeout: 10        # global default, seconds

models:
  docker-llama:
    unloadTimeout: 30    # docker stop is slow
```

It applies to every unload — TTL expiry, a manual unload, or a swap. A model
whose `unloadTimeout` is `0` uses the global value.

Raise it for anything slow to shut down: containers, vLLM, anything with a
`cmdStop` that talks to another daemon. Too low and FancyLM force-kills a
process mid-shutdown, which can leave a container running and its VRAM held.

For a custom `cmd` running Docker, name the container and set a matching
`cmdStop`. FancyLM otherwise stops
the local Docker client process, which can leave the container running. A
ten-minute idle timeout for a container therefore needs both settings:

```yaml
models:
  docker-llama:
    cmd: >-
      docker run --rm --name ${MODEL_ID} -p 127.0.0.1:${PORT}:8080
      -v /srv/models:/models:ro ghcr.io/ggml-org/llama.cpp:server
      -m /models/chat.gguf --host 0.0.0.0 --port 8080
    ttl: 600
    cmdStop: docker stop ${MODEL_ID}
    unloadTimeout: 30
```

## Unloading on demand

```console
$ curl http://localhost:8080/unload                        # everything
$ curl -X POST http://localhost:8080/api/models/unload      # everything
$ curl -X POST http://localhost:8080/api/models/unload/qwen-coder
```

The web UI's model list has an unload button per model that hits the same
endpoint.

## Pausing inference

An unload only lasts until the next request loads a model again. To keep the
GPU free, for example while playing a game, pause inference:

```console
$ curl -X POST http://localhost:8080/api/models/pause    # unload all, reject requests
$ curl -X POST http://localhost:8080/api/models/resume
```

The Models page has a Pause / Resume button that does the same, and a banner
across the top of the web UI shows while inference is paused.

While paused, every request for a local model (`/v1/...`, `/upstream/...`,
`/comfyui/...`, `/audiocpp/...`) gets a `503` with the message
`all inference is paused`, and startup preloading is skipped. Requests that
are running when you pause are stopped with their model. Peer models are not
affected. A config reload keeps the pause; restarting FancyLM clears it.

## Picking a value

- **Single GPU, one model at a time.** TTL buys you little — swapping already
  evicts the old model. The default timeout also reclaims the last resident.
- **Several models resident together** (see `guides/routing/groups-and-matrix`). TTL is how
  you reclaim VRAM from the ones that have gone quiet. Something in the 300–900
  second range is a reasonable start.
- **Slow-loading models** (large weights, vLLM). A short TTL is expensive — you
  pay a long cold start on the next request. Choose a longer idle timeout to reduce cold starts.

## Related

- `reference/config/globalTTL` and `reference/config/unloadTimeout`
- `guides/routing/groups-and-matrix` — controlling what runs together
