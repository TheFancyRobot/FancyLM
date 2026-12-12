# kubeswap

`kubeswap` is a wrapper program that lets FancyLM manage inference
backends in a Kubernetes namespace the same way it manages docker backends:
the model's `cmd` launches `kubeswap serve`, which creates (or adopts) a
Deployment + Service for the model and proxies a local port to the backend
pod; the model's `cmdStop` runs `kubeswap delete` to tear the objects down.

It is **engine-agnostic**: it runs any HTTP server container (llama-server,
sd-server, whisper-server, audiocpp_server, ...) and proxies the local port
to it. Engines differ only in the container args, the command to run, and
the health endpoint — all covered by flags. Each backend pod uses the engine image selected for its model.

It provides seven subcommands:

- `serve`: used as a model's `cmd`. Ensures the model's PVCs, Deployment and
  Service exist (adopting them if a previous run left them), then runs a
  forward proxy from `--listen` to the backend pod. The proxy answers
  `--check-path` (default `/health`) with 200/503 **from the pod's readiness
  state** and 503 for everything else until the pod is Ready, so
  FancyLM's health check gates on real readiness regardless of what
  health endpoint the engine itself exposes. Pod logs are forwarded to
  stderr. SIGTERM exits **without deleting anything** — the Deployment is
  kept so the next `serve` adopts it. (On a *clean* FancyLM shutdown or
  config reload, `cmdStop` runs first and unloads the backends; the
  keep-on-SIGTERM path is what matters for abnormal deaths — SIGKILL, node
  loss — and for models configured without a `cmdStop`.) A *failed*
  backend is different: when the pod's container crashes (Terminated or
  CrashLoopBackOff), `serve` flushes the pod log tail, deletes the
  Deployment and Service it manages for the model, and **exits with the
  backend's exit code**, so FancyLM sees the command fail instead of
  running its health-check timeout out. A crashed backend needs
  intervention, not time.
- `start`: like `serve` without the proxy. Creates (or adopts) the
  model's PVCs, Deployment and Service and exits. Use it to pre-warm a
  model so the first request is fast, or to manage a backend by hand
  without a live router. Idempotent: a second run adopts the existing
  deployment (replacing it only with `--strict`).
- `delete`: used as a model's `cmdStop`. Deletes the model's Deployment and
  Service (and the PVCs kubeswap itself created, with `--delete-volumes`),
  then waits for the pods to terminate so the GPU is released before
  FancyLM considers the stop done. A running `serve` process observes the
  deployment deletion and exits on its own.
- `gc`: one-shot garbage collection. Deletes managed workloads whose model
  is no longer in the given model list (`--models`) or FancyLM config
  (`--config path/to/config.yaml`). Use it to clean up leftovers from removed
  or renamed models.
- `status`: prints the managed workloads in the namespace, including why
  a not-ready pod is not ready (scheduler verdict, container waiting
  state, or "starting").
- `logs`: prints a model's backend container logs (`--tail`, `--follow`) —
  the quick way to see why a model fails to load.
- `version`: prints version and build information.

## Why use this?

FancyLM's lifecycle engine (TTL, preload, eviction, config reload) works
on anything that looks like a process with a local proxy port. `kubeswap`
gives a Kubernetes backend exactly that shape, so all of FancyLM's model
management applies unchanged: a model config with `cmd: kubeswap serve ...`
swaps in and out of the GPU just like a docker backend does.

Each model gets one pod (one instance per model), scheduled onto a GPU node
via `--gpu` + `--node-selector`, with the model weights on a (usually shared)
PVC and (for llama-server) slot state on an emptyDir or PVC for the engine's
built-in `--slot-save-path`.

## Scope and design

Deliberate boundaries for this first pass (the wrapper is meant to be
upstreamable on its own):

- **No CRDs, no FancyLM core changes.** `kubeswap` is its own `main` under
  `cmd/kubeswap/`; the only Kubernetes dependency (`client-go`) is confined
  to it. The FancyLM server binary stays free of Kubernetes code and
  never talks to the cluster — every model feature (group/matrix routers,
  TTL, unloading, preload, eviction, config reload) works unchanged.
- **One instance per model, no load balancing.** Each model gets exactly one
  pod; multi-instance scaling is explicitly out of scope for now.
- **Dumb proxy, no routing brain.** The `serve` proxy is a plain HTTP
  passthrough mirroring FancyLM's peer proxy for SSE
  (`X-Accel-Buffering: no`) and client cancellation — no API-key injection,
  model-name rewriting, or inflight accounting: all of FancyLM's
  middleware runs *before* the wrapper.
- **Poll, don't watch.** `serve` polls the cluster once per second
  (`--poll`) — deliberately not an informer: fake-clientset-testable, no
  warm-up/resync edge cases, and 1 s latency is irrelevant next to model
  load times.
- **No in-place spec updates.** Config changes flow through FancyLM's
  normal unload → reload lifecycle (delete → create); `--strict` covers
  manual drift on a live Deployment.
- **Deterministic rendering.** Flag → Deployment/Service/PVC rendering is a
  pure function, unit-tested without a cluster. Backend Deployments use
  `strategy: Recreate` (single instance — a rolling update would briefly
  run two pods fighting over the same GPU/PVC) and
  `terminationGracePeriodSeconds` from `--grace`.

## Prerequisites

- A Kubernetes cluster reachable with either:
  - an in-cluster ServiceAccount token (when FancyLM runs as a pod), or
  - a kubeconfig (`KUBECONFIG` or `~/.kube/config`) for a host-side
    FancyLM.
- RBAC for the namespace: the [Helm chart](chart/) renders a
  starter ServiceAccount + Role + RoleBinding (deployments/services
  create-get-list-watch-delete, PVCs get/create/delete, pods get/list,
  pod logs); the rules are overridable via `rbac.rules`.
- A StorageClass that supports `ReadWriteMany` if the model cache PVC should
  be reachable from every GPU node (e.g. longhorn, nfs). kubeswap creates
  missing PVCs with `--pvc-size` / `--pvc-class` / `--pvc-access-mode`;
  pre-created PVCs are adopted as-is and never relabeled.

## Installation

Build the binary from source:

```bash
go build -o kubeswap ./cmd/kubeswap
# or: make kubeswap
```

Or use the default engine-free FancyLM image, which ships `/usr/local/bin/kubeswap`
built from the same revision.

## Deploying the head-end with Helm

The chart in [`chart/`](chart/) deploys the whole
head-end: ServiceAccount + RBAC, the ConfigMap (from inline config), the
Deployment (with the `kubeswap gc` init container), the Service, and
optional Ingress / Gateway API exposure. Its full values reference and
worked examples are in the [chart README](chart/README.md).

After a release, install its chart from GHCR. Tag `vNNN` publishes chart
`NNN.0.0` with appVersion `vNNN` and the matching engine-free `vNNN` image.

```bash
helm install fancylm oci://ghcr.io/thefancyrobot/charts/fancylm \
  -n fancylm --create-namespace
```

For development, install from a checkout instead (floating image tag by
default):

```bash
helm install fancylm ./cmd/kubeswap/chart \
  -n fancylm --create-namespace
```

The head-end starts with an empty catalog. Add `-f cmd/kubeswap/chart/examples/smollm2.yaml`
to try an on-demand CPU pod using the upstream llama.cpp image. The model downloads on first request.

- **Your own models** — `--set-file config.inline=/path/to/config.yaml`
  (templated, so `{{ .Release.Namespace }}` works in model commands); a
  complete multi-engine config is the
  [kubeswap examples article](../../docs/kb/examples/kubeswap-kubernetes.md).
- **Model cache PVC** — list it under `extraResources` (rendered verbatim,
  tracked by helm) and reference it from the models' `--volume` flags.
- **Existing ConfigMap** — `config.existing: <name>` (the chart renders no
  ConfigMap of its own).
- **Ingress / Gateway API** — `ingress.enabled` / `gateway.enabled` (create
  or attach to a Gateway); TLS is the standard ingress-level `tls` list.
- **LoadBalancer** — `service.type: LoadBalancer` (+ `loadBalancerIP` /
  `loadBalancerSourceRanges`); ClusterIP is the default.

For a local install, make the engine-free router image available to the
cluster and set `image.repository` and `image.tag` accordingly.

## Usage in FancyLM

### As a model's `cmd`

Everything after `--` becomes the backend container's arguments.

Choose a backend image for the model's hardware. The upstream llama.cpp
server images accept the server arguments directly.

```yaml
models:
  lfm25-230m:
    proxy: 127.0.0.1:${PORT}
    cmd: |
      kubeswap serve
      --listen 127.0.0.1:${PORT}
      --model lfm25-230m
      --namespace fancylm
      --image ghcr.io/ggml-org/llama.cpp:server-vulkan
      --gpu amd.com/gpu=1
      --node-selector feature.node.kubernetes.io/amd-gpu=true
      --volume pvc:fancylm-models:/models:ro
      --
      --model /models/LFM2.5-230M-Q4_0.gguf
      --port 8080
      --ctx-size 4096
      --threads 8
    cmdStop: kubeswap delete --model lfm25-230m --namespace fancylm --wait 60s
    ttl: 30m
```

Use `--command` to override a backend image's entrypoint when selecting a
different executable.

#### GPU (NVIDIA, `nvidia.com/gpu` device plugin)

```yaml
models:
  qwen25:
    proxy: 127.0.0.1:${PORT}
    cmd: |
      kubeswap serve
      --listen 127.0.0.1:${PORT}
      --model qwen25
      --namespace fancylm
      --image ghcr.io/ggml-org/llama.cpp:server-cuda13
      --gpu nvidia.com/gpu=1
      --volume pvc:fancylm-models:/models:ro
      --
      -hf bartowski/Qwen2.5-0.5B-Instruct-GGUF:Q4_K_M
      --port 8080
      --ctx-size 4096
    cmdStop: kubeswap delete --model qwen25 --namespace fancylm
    ttl: 30m
```

#### GPU (Dynamic Resource Allocation, existing `ResourceClaim`)

On a cluster where the GPU driver publishes devices through DRA (e.g. the
NVIDIA DRA driver) instead of a device plugin, there is no `nvidia.com/gpu`
resource to request. Create a `ResourceClaim` in the namespace and attach it
with `--resource-claim`; the scheduler places the pod on the node holding
the allocated device. Pods that reference the same claim share its device.

```yaml
models:
  qwen25:
    proxy: 127.0.0.1:${PORT}
    cmd: |
      kubeswap serve
      --listen 127.0.0.1:${PORT}
      --model qwen25
      --namespace fancylm
      --image ghcr.io/ggml-org/llama.cpp:server-cuda13
      --resource-claim gpu=single-gpu
      --volume pvc:fancylm-models:/models:ro
      --
      -hf bartowski/Qwen2.5-0.5B-Instruct-GGUF:Q4_K_M
      --port 8080
      --ctx-size 4096
    cmdStop: kubeswap delete --model qwen25 --namespace fancylm
    ttl: 30m
```

#### CPU (no `--gpu`, no node selector; lavapipe Vulkan works)

```yaml
models:
  smollm2:
    proxy: 127.0.0.1:${PORT}
    cmd: |
      kubeswap serve
      --listen 127.0.0.1:${PORT}
      --model smollm2
      --namespace fancylm
      --image ghcr.io/ggml-org/llama.cpp:server
      --volume pvc:fancylm-models:/models:ro
      --
      --model /models/SmolLM2-135M-Instruct-Q4_K_M.gguf
      --port 8080
      --ctx-size 2048
      --threads 4
    cmdStop: kubeswap delete --model smollm2 --namespace fancylm
    ttl: 30m
```

### Other engines (sd.cpp, whisper.cpp, audio.cpp, ...)

The wrapper is engine-agnostic, and FancyLM already routes image,
TTS/ASR and rerank endpoints, so other engines work end to end with config
alone. The following multi-engine examples use an optional development image.
Build `fancylm:unified-vulkan` locally and load it onto every eligible node,
or supply a backend image containing the indicated executable.

Three things differ per engine:

1. `--command` — the server binary to run (only needed when the image's
   default command is not that server; the unified image needs it, its
   entrypoint runs FancyLM itself).
2. `--health-path` — the engine's **real** health endpoint; it drives the
   in-pod readiness probe, so it must return success once the engine is
   up (`/health` for llama-server/whisper-server/audiocpp_server,
   `/v1/models` for sd-server).
3. `--port` — the container's listen port (must match the engine's
   listen flag).

FancyLM's own health check (`checkEndpoint`, default `/health`) needs no
per-engine configuration: `serve` answers `--check-path` (default `/health`)
itself from pod readiness, independent of the engine's endpoints.

stable-diffusion.cpp (`sd-server`) serves its readiness endpoint at
`/v1/models` (its OpenAI route; there is no `/health`), and a model is
several files (diffusion model, VAE, text encoder, ...):

```yaml
models:
  krea-2-turbo:
    proxy: 127.0.0.1:${PORT}
    cmd: |
      kubeswap serve
      --listen 127.0.0.1:${PORT}
      --model krea-2-turbo
      --namespace fancylm
      --image fancylm:unified-vulkan
      --command sd-server
      --gpu amd.com/gpu=1
      --node-selector feature.node.kubernetes.io/amd-gpu=true
      --health-path /v1/models
      --volume pvc:fancylm-models:/models:ro
      --
      --listen-port 8080
      --listen-ip 0.0.0.0
      --diffusion-model /models/Krea-2-Turbo-Q4_K_M.gguf
      --llm /models/Qwen3-VL-4B-Instruct-Q4_K_M.gguf
      --vae /models/wan_2.1_vae.safetensors
      --offload-to-cpu
    cmdStop: kubeswap delete --model krea-2-turbo --namespace fancylm --wait 60s
    ttl: 7200
```

Note: `healthCheckTimeout` is a **global** FancyLM setting (top-level in
`config.yaml`), not per-model — a per-model entry is silently discarded.
Size the global value for the slowest backend; the image models above load
10-16GB of weights on their first request, so a small cluster typically
needs `healthCheckTimeout: 600` or more.

whisper.cpp (ASR) loads **Whisper-family** models only (`.bin`/`.gguf`
whisper and distil-whisper weights — not, e.g., parakeet or other CTC
models), has `/health`, so the probe defaults are fine. `--inference-path`
points the OpenAI-compatible route at the path FancyLM proxies:

```yaml
models:
  distil-whisper-lgv3:
    proxy: 127.0.0.1:${PORT}
    cmd: |
      kubeswap serve
      --listen 127.0.0.1:${PORT}
      --model distil-whisper-lgv3
      --namespace fancylm
      --image fancylm:unified-vulkan
      --command whisper-server
      --volume pvc:fancylm-models:/models:ro
      # whisper.cpp's server binds 127.0.0.1 by default — pass --host 0.0.0.0
      --
      --host 0.0.0.0
      --port 8080
      --model /models/distil-large-v3-q5_0.bin
      --inference-path /v1/audio/transcriptions
    cmdStop: kubeswap delete --model distil-whisper-lgv3 --namespace fancylm
    ttl: 7200
```

audio.cpp (TTS) reads a JSON server config; its `models[].id` **must equal
the FancyLM model id** (the server rejects unknown `model` request
fields). Voice cloning needs a reference WAV **and its transcript**
(`reference_text`); voice presets make OpenAI-style `{model, input, voice}`
bodies work — the `voice` value must be a preset name (a `voice` that does
not match a preset is an error, and the default preset is only used when
`voice` is absent, so declare the names clients send). The config file
lives on the model cache volume (or any mounted path):

```yaml
models:
  qwen3-tts-06b:
    proxy: 127.0.0.1:${PORT}
    cmd: |
      kubeswap serve
      --listen 127.0.0.1:${PORT}
      --model qwen3-tts-06b
      --namespace fancylm
      --image fancylm:unified-vulkan
      --command audiocpp_server
      --volume pvc:fancylm-models:/models:ro
      --
      server
      --config /models/qwen3-tts-server.json
      --backend cpu
    cmdStop: kubeswap delete --model qwen3-tts-06b --namespace fancylm
    ttl: 7200
```

```json
// /models/qwen3-tts-server.json
{
  "host": "0.0.0.0",
  "port": 8080,
  "models": [
    {
      "id": "qwen3-tts-06b",
      "family": "qwen3_tts",
      "path": "/models/qwen3-tts-0.6b-base-q8_0.gguf",
      "task": "tts",
      "mode": "offline",
      "voice_presets": {
        "alloy": {
          "voice_ref": "/models/tts-ref.wav",
          "reference_text": "Some call me nature. Others call me Mother Nature. I've been here for over 4.5 billion years. 22,500 times longer than you."
        },
        "default": {
          "voice_ref": "/models/tts-ref.wav",
          "reference_text": "Some call me nature. Others call me Mother Nature. I've been here for over 4.5 billion years. 22,500 times longer than you."
        }
      },
      "default_voice_preset_id": "default"
    }
  ]
}
```

All four engine families above (llama-server, sd-server, whisper-server,
audiocpp_server) have been verified end to end through FancyLM on a
k3s cluster: on-demand pod provisioning, streaming image/audio generation,
and `cmdStop` teardown. A complete copy-paste config with all four engines,
ready to feed the [Helm chart](chart/) as `config.inline`, is the
[`kubeswap` examples article](../../docs/kb/examples/kubeswap-kubernetes.md).

Notes:

- Model files all live on the model cache volume; the layout is yours —
  the container args just point at paths (directories mount like any other
  path).
- Engines with a health endpoint other than `/health`: point `--health-path`
  at it (or at any endpoint that only returns success once the engine is
  ready — `/v1/models` for sd-server). `--check-path` only matters if you
  want the wrapper's self-answered check at a different path than `/health`.
- FancyLM's slot/session management (phase 2, FancyLM core) applies
  only to llama-server models; other engines are unaffected. For
  llama-server, `--volume emptydir:slots:/slots` or
  `--volume pvc:<name>:/slots` gives the engine's built-in
  `--slot-save-path` somewhere to write.

### Naming

The Deployment name is the model ID translated to lowercase alphanumerics
and dashes (up to 50 chars) plus a short hash of the **original** ID
(e.g. `author/model:v1` → `author-model-v1-9a3b7c1d`); the Service is the
Deployment name plus `-svc`. The hash makes names collision-resistant:
distinct IDs that sanitize to the same string (`Model_A` and `model-a`)
or share a long prefix still get distinct objects. The original ID is
preserved in the `fancylm.io/model-id` annotation; every object is
labeled `fancylm.io/managed-by=fancylm` and
`fancylm.io/model=<sanitized>`. Adoption and deletion verify the
managed-by and model-id metadata against the requested model ID before
acting, so a model can never adopt or tear down another model's backend.
Pod *selection* (the Deployment and Service selectors, the wrapper's
proxy/health/log lookups, and delete waits) additionally uses the label
`fancylm.io/deployment=<deployment name>`, which IS unique per model —
the sanitized `model` label alone is not, so sibling models with
sanitizingly-identical IDs can never be confused at the pod level either.
Adoption and deletion look objects up by exact name, never by that
coarse label, for the same reason.

Use the **configured model ID** in `cmdStop`/`gc`, not the sanitized name.

Note that FancyLM substitutes only `${PID}` in `cmdStop` (unlike `cmd`,
which also gets `${PORT}`) — the model ID and namespace in `cmdStop` must be
literal text.

### Volumes

`--volume` takes `kind:name:path[:ro]`, repeatable:

- `pvc:fancylm-models:/models:ro` — existing or auto-created PVC
- `emptydir:slots:/slots` — per-pod scratch (KV slot state)
- `hostpath:/data/models:/models:ro` — path on the scheduled node.
  Hostpath volumes escape the namespace boundary (the pod reads and,
  without `:ro`, writes that part of the node), so kubeswap logs a
  warning when one is used.
- `nfs:nas.lan/export/models:/models:ro` — NFS export mounted directly
  (`server/export`), with no PersistentVolume or PVC to create.

PVCs that already exist are adopted as-is (a shared model cache is typically
pre-created once, RWX, by the operator); missing ones are created with
`--pvc-size` (default `1Gi`), `--pvc-class` (default: cluster default) and
`--pvc-access-mode` (`rwo` or `rwx`). `delete --delete-volumes` only removes
PVCs kubeswap created itself (labeled); pre-created claims survive.

### Head-end in a cluster vs on the host

Both work. In-cluster, FancyLM runs as a pod with the `fancylm`
ServiceAccount and `kubeswap` uses the pod's token; the proxy targets the
backend **pod IP** directly, so no extra network exposure is needed. On the
host, `kubeswap` falls back to the standard kubeconfig loading rules. If your
CNI does not let the head-end reach pod IPs, point `--upstream` at a
reachable URL (e.g. a manual port-forward) — the wrapper then uses it
verbatim instead of discovering the pod IP.

### Garbage collection

After removing models from your config, collect the orphaned workloads:

```bash
kubeswap gc --namespace fancylm --config /etc/fancylm/config/config.yaml
# or with an explicit allow-list:
kubeswap gc --namespace fancylm --models lfm25-230m --models qwen25
```

With an explicitly empty `models` map or only `peers`, GC skips collection and leaves existing workloads in place.

A convenient pattern is an initContainer on the head-end that runs `gc` once
per start (the head-end config is already a ConfigMap mount):

```yaml
initContainers:
- name: kubeswap-gc
  image: <fancylm image>
  command: ["/usr/local/bin/kubeswap", "gc", "--namespace", "fancylm",
            "--config", "/etc/fancylm/config/config.yaml"]
```

### Adoption and strict mode

If a Deployment with the model's name already exists, `serve` adopts it —
backends left over from an abnormal head-end death (SIGKILL, node loss) or a
model without a `cmdStop` keep running, with no model reload. With
`--strict`, a
deployment whose image/command/args/env/resources/probe paths drifted from
the config is deleted and recreated instead of adopted. The replacement
waits for the old deployment's deletion to actually complete (bounded at
5 minutes) before creating, and retries creation while the name is still
reserved — a successful Delete can return while the object is still
terminating, and creating against that window would lose the name
entirely (no replacement, and the next poll would shut the wrapper
down).

### Flag reference

`serve` (global `--namespace` default `fancylm`, `--kubeconfig` default:
in-cluster config else standard kubeconfig rules):

| flag | default | meaning |
|---|---|---|
| `--listen` | (required) | local proxy address, e.g. `127.0.0.1:${PORT}` |
| `--model` | (required) | FancyLM model ID (source of object names) |
| `--image` | (required) | backend container image |
| `--port` | `8080` | container listen port (probe + upstream target); 1-65535 |
| `--command` | (image entrypoint) | container command token, repeatable; exec'd directly (no shell), overriding the image's entrypoint — the unified image needs it (its entrypoint runs FancyLM, not a backend server); use the full path if the binary is not on the container's `PATH` |
| `--health-path` | `/health` | backend health endpoint (readiness probe) |
| `--check-path` | `/health` | path the wrapper answers itself from pod readiness (200 ready / 503 + reason); point consumers' health checks here |
| `--liveness-path` | (health-path) | backend liveness probe endpoint |
| `--probe-timeout` | `5s` | readiness/liveness probe request timeout |
| `--startup-timeout` | `10m` | model loading time the **startup probe** tolerates before the pod restarts; it also gates readiness/liveness until the backend answers once (FancyLM's global `healthCheckTimeout` should be at least this long) |
| `--gpu` | — | GPU resource, e.g. `amd.com/gpu=1` (sets requests **and** limits — GPUs are exclusive) |
| `--resource-claim` | — | attach an existing DRA ResourceClaim `name=claim` to the pod and the container, e.g. `gpu=my-gpu-claim` (repeatable; `name` is a DNS-1123 label, unique per pod) |
| `--request` | — | resource request `name=quantity`, e.g. `cpu=2`, `memory=4Gi` (repeatable; overrides `--gpu` for the same key) |
| `--limit` | — | resource limit `name=quantity`, e.g. `cpu=4` (repeatable; overrides `--gpu` for the same key) |
| `--service-port` | — | extra Service port `name:port` (repeatable; e.g. expose backend metrics) |
| `--env` | — | `KEY=VALUE` container env, repeatable |
| `--node-selector` | — | `key=value`, repeatable |
| `--toleration` | — | `key:operator:value:effect` (operator Equal or Exists, default Equal; effect NoSchedule/PreferNoSchedule/NoExecute or empty for any effect; value must be empty with Exists; key must not be empty with Equal), repeatable |
| `--label` | — | extra pod label `K=V`, repeatable; `fancylm.io/managed-by`, `fancylm.io/model`, `fancylm.io/deployment` and `app.kubernetes.io/name` are reserved |
| `--annotation` | — | extra pod annotation `K=V`, repeatable; the value may contain `=`; `fancylm.io/model-id` is reserved; keys in the `kubernetes.io`/`k8s.io` domains are ignored by `--strict` (reserved for Kubernetes, e.g. the rollout controller's `deployment.kubernetes.io/revision`) |
| `--service-account` | namespace default | service account for the backend pod |
| `--volume` | — | `pvc:name:path[:ro]`, `emptydir:name:path[:ro]` or `hostpath:nodePath:mountPath[:ro]` or `nfs:server/export:mountPath[:ro]`, repeatable |
| `--pvc-size` | `1Gi` | size for PVCs kubeswap must create |
| `--pvc-class` | cluster default | StorageClass for created PVCs |
| `--pvc-access-mode` | `rwo` | `rwo` or `rwx` for created PVCs |
| `--grace` | `30s` | pod terminationGracePeriodSeconds |
| `--strict` | `false` | replace a drifted deployment instead of adopting it |
| `--upstream` | discovered pod IP | fixed proxy upstream URL |
| `--poll` | `1s` | cluster state poll interval |
| `--proxy-response-timeout` | `300s` | bound on how long a ready backend may take before sending response headers; CPU image generation can need several minutes per image (`0` disables the bound) |
| `--no-logs` | `false` | disable pod log forwarding |
| `--` | — | everything after becomes the container args |

`start`: the same flags as `serve` minus the proxy-only ones
(`--listen`, `--check-path`, `--upstream`, `--poll`,
`--proxy-response-timeout`, `--no-logs`), plus the `--` container args.

`delete`: `--model` (required), `--delete-volumes`, `--wait` (default `30s`;
`0` = do not wait). Keep `--wait` (and `--grace`) within FancyLM's
`unloadTimeout` — FancyLM gives up on the stop when that budget expires
and kills the wrapper, which can leave the pod terminating behind it.

`gc`: `--models` (repeatable or comma-separated allow-list), `--config`
(FancyLM config.yaml — its model keys survive), `--delete-volumes`,
`--dry-run` (print the collection plan without deleting anything).

`status`: `--watch` (keep refreshing; for interactive use, Ctrl-C to
stop), `--interval` (refresh period, default `5s`). A transient API
error during a watch is printed and the watch continues.

`logs`: `--model` (required), `--tail` (default `100`; `0` = all lines),
`--follow` (keep streaming until the pod or container stops).

`version`: none.

### Troubleshooting

- `kubeswap status` — quick view of models, pods and readiness; the
  REASON column says why a not-ready pod is not ready (no GPU capacity,
  image pull failure, crash loop, ...).
- `kubeswap logs --model <id>` — the backend's own logs; model load errors
  (bad path, OOM, missing device) show up here.
- A model that stays in loading while its pod is Running: once the
  configured startup window (`--startup-timeout`, default ten minutes)
  has elapsed without the pod becoming ready, the REASON column (and the
  wrapper's log) escalates from `starting` to `running Xm, still not
  ready (probe failing?)`. That means the backend is up but the
  readiness probe cannot pass — most often the engine bound to 127.0.0.1
  (engines default to loopback without an explicit host flag; its log
  says `listening on http://127.0.0.1:…`): add `--host 0.0.0.0` (or the
  engine's equivalent) to the model's backend args, or fix
  `--health-path`. (A load inside the window still reads `starting` —
  that is a normal slow load, not a stuck probe.)
- A model whose backend crashes fails fast: `serve` detects the crashed
  container within one poll, flushes the pod logs, tears down the model's
  Deployment and Service, and exits with the backend's exit code —
  FancyLM reports the load failure ("upstream command exited
  prematurely") within seconds instead of waiting out
  `healthCheckTimeout`, and a model that was already running transitions
  to stopped. Read the forwarded logs for the crash cause, fix it, and
  the next request rebuilds the backend. (If you want the old
  behaviour — sit through the health-check timeout — nothing to change:
  the detection only acts on an actually crashed container, so a healthy
  but slow load is unaffected.)
- To apply a config fix to a model that is already failing, run
  `kubeswap delete --model <id>` first (or run serve with `--strict`):
  a plain adoption keeps the old spec.
- `serve` forwards pod logs to stderr with a `[pod/<name>]` prefix, which
  FancyLM records in its log monitor.
- While the pod is not Ready, the proxy answers every request with 503 and
  JSON `{"status":"not-ready","reason":"..."}` (pod phase, waiting reason,
  restart counts) — the reason is visible in FancyLM's health checks.
- `kubeswap status`/`gc`/`delete` all take `--namespace` (default
  `fancylm`); pass it explicitly when the release lives in another
  namespace (the RBAC role is namespaced).
- If log forwarding is refused by RBAC it is disabled once with a warning
  (transient "container still starting" errors are retried automatically).

`kubeswap` is part of the FancyLM project and documented here in that
context; it does work standalone against any HTTP server container
(kubeconfig + the `--listen` port), should anyone want that.

See also the knowledge base article `docs/kb/guides/tools/kubeswap.md`.
