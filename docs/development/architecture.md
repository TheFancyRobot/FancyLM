# FancyLM architecture

The Go process serves the dashboard, client APIs and management APIs. A
local worker owns its inference engine. A peer owns its own lifecycle.
The router image ships the client needed to start sibling containers.
Installing the router alone does not download model weights or start GPU
workers.

## Request path

```mermaid
flowchart TD
    C[Client] --> H[Listener and reload gate]
    H --> S[Server middleware and model resolution]
    S --> P[Peer proxy]
    S --> L[Local scheduler]
    L -->|ready and slot available| W[Worker]
    L -->|managed cold start| Q[Placement queue]
    L -->|command cold start| R[Process readiness]
    Q --> F[Engine selection and fit probe]
    F -->|wait for capacity| Q
    F -->|admit| R
    R -->|ready| L
    W --> M[Usage and cost accounting]
    P --> M
    M --> C
```

[Server routing](../../internal/server/server.go) composes the request
chains. Resolve the client model through aliases, profiles and selectors
before deciding where it runs. Request context carries the target identity.
Keep the stable ID separate from the dashboard label and the upstream
name. Peer metadata comes from the configured or refreshed remote catalog.

A request to list models does not launch them. The server combines configured
capabilities with cached discoveries. See [upstream compatibility](upstream-compat.md)
before changing detection, token counters or capability inference.

## Admission and resource ownership

The [router event loop](../../internal/router/design.md) owns scheduler
state. It grants ready workers, tracks active work and coordinates shared
starts. A stream holds its slot until the handler finishes. Ignored
WebSockets can only attach to a ready local worker and may drop when it stops.

For a managed cold start, [StartSwap](../../internal/router/base.go)
joins one [placement queue](../../internal/router/placement_queue.go)
ticket per shared start. The queue has its own mutex because probes and
cancellation run outside the scheduler loop. A capacity miss yields the
turn so another model can fit. Equal-priority waiters rotate. Cancellation
removes the ticket. A successful start holds the turn through readiness.

1. [Inventory](../../internal/router/placement.go) combines physical GPU
   readings and live reservations. Memory released temporarily by an engine
   remains reserved. Admission also records the estimated memory already
   used outside the router. The free-memory cap retains the largest such
   estimate among the active workers on each card. A multi-GPU PolyStrata launch holds its cards together.
2. [Selection](../../internal/placement/selection.go) evaluates compatible
   artifacts and runtime names. A saved pin restricts the candidate list.
   An automatic choice can prefer a plan with no eviction. The engine
   adapter returns arguments, environment, per-card needs and optional
   victims. Plans that depend on available host RAM are recomputed before
   eviction. CPU plans have no GPU needs.
3. Only idle whole workers are eligible. Sort by total reserved VRAM,
   breaking ties by oldest use. Revalidate the local victims on the event
   loop before stopping them. The optional cooperating worker endpoint is
   a separate ownership boundary. Recheck memory after reclamation.
4. [Worker launch](../../internal/placement/placement.go) uses the selected
   environment. Docker probes and workers use pinned container and image
   identities. The process must pass readiness before serving. Active work
   prevents idle expiry. An explicit pause or unload can interrupt work.

The global concurrency limit, per-model serving slots, placement wait
and worker readiness timeout apply at different stages. See
[capacity and queues](../kb/guides/routing/capacity-and-queues.md).

## Engine boundaries

| Runtime | Input and placement contract |
| --- | --- |
| llama.cpp | GGUF and matching fitter. Try GPU placement and eligible CPU expert offload. The CUDA server-fit extension is limited to compatible single-card text generation. |
| ik_llama.cpp | Explicit override with a matching llama.cpp fitter. The fork uses its own launch flags and reserves the selected cards. |
| PolyStrata | Prepared profile and separate runtime. A managed binding keeps the original GGUF for fallback. The adapter chooses a split and applies context changes to a private profile. |
| OpenVINO | Named Docker image, compatible IR export, Intel CPU and host RAM check. A single text slot performs a startup self-test and rejects padding during generation. |
| vLLM and SGLang | Compatible checkpoint directory and matching runtime environment. Configure the engine explicitly. |
| Simulated | Synthetic card capacities for lifecycle tests in a separate instance. |

[The placement guide](../kb/guides/routing/gpu-placement.md) covers supported
models, platform limits and configuration. [PolyStrata setup](../../internal/polystrata/)
uses a separate Docker volume. Catalog bindings, installed files and active
worker processes have different lifetimes. Removing a binding changes the
catalog. Removing the runtime also affects its managed files.

## Configuration, state and reloads

[Configuration loading](../../internal/config/load.go) merges YAML sources,
discovered models and persisted edits, applies managed bindings and validates
the result. The SQLite store holds library state, overrides and activity.
Keep the store and external model volumes when replacing the router image.
The Svelte dashboard uses the [management API](../kb/guides/api-integration/dashboard-api.md)
and event streams. Model command edits require the separate editor key.

- A file reload or SIGHUP uses the [reload gate](../../reload.go) to wait
  for admitted requests, including queued and streaming work. New requests
  wait behind the drain. Health, selected status streams and cancellation
  stay accessible. A long-running tracked session can delay reload.
- A dashboard catalog edit runs inside a request. It tries to acquire
  exclusive catalog access and checks that local workers are unloaded.
  A busy catalog returns a conflict. Runtime installation without a binding
  change can persist without replacing the serving catalog.
- [Server replacement](../../fancylm.go) prepares the new server before
  stopping the old one, then starts the replacement after ports and devices
  are released. The pause flag survives reload and clears on restart.

## Observability and pricing

Performance monitors supply device snapshots. Activity records request
timing, token counts and costs. Captures are separate and may include
sensitive content. See [monitor development](performance-monitor.md) and
[storage controls](../kb/guides/operations/observability-storage-and-activity.md).

The price book resolves manual overrides, configured rates and eligible
market matches. The request meter takes a rate snapshot at admission to
the metrics middleware. Catalog discovery uses the same resolution path
and converts USD per million to decimal USD per token. Unknown rates stay
absent. [Token pricing](../kb/guides/operations/token-pricing.md) describes
cache accounting, streams and preserving upstream cost fields.

## Verification

Follow [testing](testing.md). Run `make test-dev` for root reload tests
and KB checks, `make test-all` for race coverage and `make test-ui` for
dashboard changes. Container fixtures verify the router/worker boundary.
Use physical hardware to qualify estimates, backend features and memory
limits. A simulated placement pass cannot establish physical throughput.
