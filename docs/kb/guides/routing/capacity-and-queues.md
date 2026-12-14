---
title: Routing capacity and request queues
summary: Configure concurrencyLimit and globalConcurrencyLimit, and understand queued work while a model is loading or busy.
category: guides
tags: [routing, queue, capacity, concurrency, concurrency-limit, max-concurrent-requests, global-concurrency-limit, rate-limit]
config_keys: [gpuPlacement.waitSeconds, healthCheckTimeout, routing, models.*.concurrencyLimit, globalConcurrencyLimit]
updated: 2026-12-14
---

# Routing capacity and request queues

There is no `models.*.maxConcurrentRequests` setting. The real per-model key
is `models.*.concurrencyLimit`, which limits active parallel requests.

For models with a `placement` block, the limit defaults to `placement.parallel`, the worker's sequence count. Requests above the limit wait in the router and take the next available serving slot in arrival order. A client that disconnects leaves the queue. Other local models return HTTP 429 at their per-model limit.

The router serializes model swaps and queues requests until the selected model
is ready. Avoid using many simultaneous client retries as a capacity control:
they create more queued work. Choose a routing policy that fits the models that
may coexist, then set client timeouts high enough for the queue and load time.

Inspect the Activity view and logs when latency grows. A queue that never drains
usually means the command, proxy, or health check is wrong; see
`guides/model-runtime/troubleshooting-model-wont-load`.

## Cold starts and serving slots

A model waiting for memory shares a single start attempt across its
callers. The router gives other waiting models a turn after a capacity
miss. It tries free capacity before reclaiming whole idle workers,
preferring the smallest total reservation. The active worker keeps all
its cards. See [GPU placement](gpu-placement.md) for engine selection.

```yaml
gpuPlacement:
  waitSeconds: 180
healthCheckTimeout: 600
```

Here a shared placement attempt can wait up to three minutes for a fit.
A placement timeout returns HTTP 503. Once admitted, the worker has a
separate readiness timeout. A busy serving slot is a different wait.
Check the queue position and wait reason under **Models** before retrying.
A zero placement timeout can leave an impossible fit queued indefinitely.

## Global concurrency limit

`globalConcurrencyLimit` is a top-level setting, separate from
`models.*.concurrencyLimit`. It caps the number of inference requests served
at once across every model combined, using a single shared semaphore:

```yaml
globalConcurrencyLimit: 8
```

The default is `0`, meaning no limit — the semaphore is not even added to the
request chain, so a default config pays no cost for the feature. Once the
limit is reached, further requests are rejected immediately with an HTTP 429
response. Clients should treat a 429 as a signal to back off and retry.

Use this to protect shared hardware (CPU, disk, network) from being
overwhelmed by traffic spread across many different models, which a per-model
`concurrencyLimit` cannot do since it only counts requests to one model at a
time.

Both limits count a websocket, such as a `/v1/realtime` session, as one request
for as long as it stays open; see `guides/api-integration/v1-realtime`.
