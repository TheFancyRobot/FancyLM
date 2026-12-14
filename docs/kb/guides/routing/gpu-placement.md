---
title: Dynamic GPU placement
summary: Configure a model once, choose cards from live free memory, and inspect worker assignments and idle timeouts.
category: guides
tags: [routing, gpu, placement, vram, moe, offload, polystrata, mtp, llama.cpp, vllm, sglang]
config_keys: [engines, models.*.placement.openvinoPath, models.*.placement.gguf, models.*.placement.draftModel, models.*.placement.mtp, models.*.placement.ikMtp, models.*.placement.polystrataMtp, models.*.placement.hybrid, models.*.placement.ramMiB, models.*.placement.expertCacheMiB, models.*.env, models.*.placement.context, models.*.placement.parallel, models.*.placement.engine, models.*.placement.gpuCount, models.*.placement.minGpuCount, models.*.placement.vramMiB, gpuPlacement.devices, gpuPlacement, gpuPlacement.waitSeconds, gpuPlacement.idleWorkerURL, gpuPlacement.docker, models.*.placement, globalTTL, models.*.ttl]
updated: 2026-12-14
---

# Dynamic GPU placement

A managed model gets a local worker port and a foreground process on its first request. For a native worker, give the router access to the model files, engine installations, Python 3 and GPU telemetry. One host process or container can manage all its visible GPUs.

```yaml
startPort: 18100
globalTTL: 300
gpuPlacement:
  reserveMiB: 1024
  waitSeconds: 0
models:
  chat:
    placement:
      engine: llama.cpp
      path: /models/chat.gguf
      executable: /opt/llama/bin/llama-server
      context: 8192
  code:
    placement:
      engine: vllm
      path: /models/code
      python: /opt/vllm/bin/python
      context: 4096
      parallel: 2
  assistant:
    placement:
      engine: sglang
      path: /models/assistant
      python: /opt/sglang/bin/python
```

The default router for managed models uses fresh physical device readings. When configuring monitors explicitly, enable idle sampling on at least one physical GPU monitor. It tries one card first, then sets of cards with sufficient headroom. A cold start holds admission until readiness, and the next start requires a newer memory sample. Live reservations cap available memory even when an engine temporarily frees buffers. Multi-GPU PolyStrata workers keep their cards together until the whole worker stops. Other processes contribute to measured use. External allocations can still change between sampling and engine startup.

For NVIDIA cards, placement uses the free-memory value reported by `nvidia-smi` when available. The driver can reserve part of the card even when no worker is running, so allocated VRAM and available VRAM are separate readings.

Under pressure, FancyLM tries idle workers in order of increasing total
reserved VRAM across all their cards. Least recent use breaks ties.
Workers with active requests or admitted waiters are protected. The router
rechecks the plan before stopping any local worker and waits for fresh
readings before launching the replacement.

**Models** shows the GPU queue position and wait reason. Cold starts
respect scheduler priority and take turns within a priority. If a model
cannot fit, other models can use available capacity while it waits.

Set `waitSeconds: 0` to keep requests queued for VRAM while clients are connected. Follow-ups for the same model share its cold start. When serving slots fill, extra requests wait for a slot. Idle workers can be evicted before their TTL expires. If a model can never fit, its requests can wait indefinitely. A positive `waitSeconds` bounds the shared placement attempt and returns HTTP 503 on expiry. The default is 120 seconds.

If another worker manager shares the cards, set `gpuPlacement.idleWorkerURL` to its cooperating endpoint, for example `http://127.0.0.1:8210/idle-workers`. Before reclaiming memory, FancyLM sends a GET to include smaller idle workers from that owner. The owner returns its idle workers oldest first, for example `[{"model":"worker-instance-token","needs":{"pci:0000:03:00.0":21500}}]`. For each worker needed to fit the request, FancyLM POSTs `{"evict":"worker-instance-token"}`. The owner must recheck the instance and active requests atomically, then return JSON `true` if it stopped the worker or `false` if it declined. Admission waits for a fresh VRAM reading. If the owner is unreachable, requests that need its memory stay queued within the configured wait.

**llama.cpp** needs matching builds of llama-server and llama-fit-params with support for device selection and memory estimates. FancyLM runs the fitter for the configured GGUF, requested tensor placement, context, batch settings, and layer split. Set `embedding: true` for an embedding server. `fitExecutable` overrides the tool location. Linux shared GGML builds with PCI device IDs support automatic mapping. If the library is unavailable, configure a one-time device map using the physical IDs on the Models page and engine device names from the same installation.

For llama.cpp on CUDA, admission adds a 128 MiB runtime allowance per selected card before applying the configured free-memory reserve. After the worker passes its health check, FancyLM can use `nvidia-smi` to show the memory attributed to that worker at startup. This includes its allocated compute buffers and CUDA runtime memory. The Models page labels the value **at load**. The placement API includes it as `startupVramMiB` alongside the admission estimate in `cards`. Usage can grow during requests. If per-process telemetry is unavailable, the page shows the estimate.

When the driver reports container-local process IDs, the router also needs `nvidia-smi` access to the worker's GPU to verify the measurement.

```yaml
gpuPlacement:
  devices:
    llama.cpp:
      "pci:0000:01:00.0": CUDA0
      "pci:0000:03:00.0": CUDA1
```

**vLLM and SGLang** require their own Linux Python environments with PyTorch and a local dense, unquantized Llama, Mistral, Qwen2 or Qwen3 safetensors checkpoint. Estimates cover the weights, KV cache at the requested context and concurrency, and startup headroom. The worker uses eager FP16 execution and tensor parallelism on matching cards. Set `context` to the per-request token limit and `parallel` to the maximum simultaneous sequences. Unsupported formats return a placement error. Physical engine estimates require calibration for each deployment.

**Models → Local** displays measured free memory and per-worker estimated allocations. Missing or stale readings suspend admission. Select **Configure** beside a local model to override its idle timeout. With an ephemeral activity store, keep the service user’s config directory writable for its separate settings database. The status API is `GET /api/placement`, with live updates at `GET /api/placement/events`. Use `PUT /api/models/idle-timeout/{model}` with `{"seconds":120}` to save a two-minute timeout, `{"seconds":0}` to disable idle unloading, or `{"seconds":null}` to restore the configured value.

For a CPU-only trial use `docs/fancylm-demo.yaml` with `make demo`. Every model in that instance uses the simulated adapter. The profile disables hardware discovery and monitoring.

## Run a GGUF larger than free VRAM

For llama.cpp generation, FancyLM first checks GPU-only splits. If none fit,
it tries to keep some experts or dense feed-forward layers in system RAM
before evicting an idle worker. It keeps the requested context. For sharded
models, point to the first shard and mount all shards in the same directory.

```yaml
models:
  large-chat:
    placement:
      engine: llama.cpp
      path: /models/large-chat.gguf
      context: 131072
      hybrid: auto
      ramMiB: 53248
      expertCacheMiB: 4096
```

Under **Models → Configure → Context and model configuration**, choose
`auto` (default), `gpu` to skip automatic offload, or `hybrid` to require
offload. Explicit llama.cpp placement environment variables such as
`LLAMA_ARG_N_CPU_MOE=12` take precedence. Remove them to restore automatic
planning.

- `ramMiB` caps estimated host buffers. Zero or omitted uses available Linux
  memory, leaving at least 4 GiB or one eighth free, whichever is greater.
- On MoE models, llama.cpp can cache frequently used experts in spare VRAM.
  Omit `expertCacheMiB` for automatic sizing, set a cap in MiB, or use zero
  to disable caching. If the server or fitter lacks cache support, FancyLM
  can still use static CPU offload.

Check **Models** or `/api/placement` for host layers, estimated RAM and the
cache budget. If no split fits, check available RAM and ensure the server
and fitter both support `--n-cpu-moe` or `--n-cpu-ffn`. CPU offload can slow
generation. A RAM estimate does not enforce a process memory limit.

## Manage inference engines

Open **Models → Inference engines** to inspect configured runtimes and
configure associated models. With Docker access, **Install** and **Update**
pull the image specified in the catalog. Running workers retain their image
until relaunched. A missing image needs a pull. If Docker is unavailable,
check socket access. Manage native executables on the host.

Set `FANCYLM_MODEL_EDITOR_KEY` to restrict changes. **Remove tag** requires
the key and an unused, explicitly tagged image. Other applications sharing
the Docker host may also use that tag.

## Install PolyStrata from Models

Open **Models → Inference engines → PolyStrata** on the Linux x86-64 Docker router. Setup
needs Docker socket access and fresh GPU readings. It recognizes matching
V620, selected Radeon RX 6000, 7900 and 9070 cards and NVIDIA GPUs. The
router and worker need access to the same Docker daemon. Keep the dashboard
on a trusted network. Set `FANCYLM_MODEL_EDITOR_KEY` to restrict changes
to operators who enter that key. Installation starts only on request.

1. Select **Install runtime**. FancyLM checks the pinned frontend and engine
   archives and installs the Python dependencies in a separate Docker volume.
2. Select **Prepare model** for an existing Qwen3.8 Flash Next UD-Q4_K_XL
   llama.cpp entry. The four original GGUF shards must be visible under a
   configured Docker model mount. FancyLM looks for `mtp/rt` next to the
   first shard and fetches missing draft tensors from Qwen on Hugging Face.
   Alternatively, use **Download** for a separate managed copy. Allow
   111.3 GB for the weights plus space for the runtime, a 1.5 GB pack
   and about 6 GB for MTP conversion.
3. Once local workers have unloaded, select **Check again**, then **Use
   PolyStrata**. The model starts on demand with text input, MTP, one slot
   and automatic placement. The default context is 131,072 tokens. Explicit
   context overrides remain in effect. Use **Configure** for context and
   GPU settings. The dashboard saves the selection in the model library.

Use **Restore llama.cpp** on a local entry or **Disable** on a managed
download before removing or updating the runtime. Updates use the version
shipped with FancyLM and copy prepared files to a new volume. Leave enough
space for both copies. **Remove** deletes managed downloads and packs
along with the runtime. Original model files and manually configured
PolyStrata profiles are independent.

If setup shows no cards, check Docker access and idle GPU monitoring.
When a shard is missing, check the mount and the original shard names.
A failed installation leaves the previous installation selected.

## Start PolyStrata on demand

Use a working [PolyStrata run profile](https://github.com/simplexai-labs/PolyStrata/blob/main/docs/UNSLOTH_Q4.md).
FancyLM starts the Python server on the first request and supplies the port
and GPU ordinals. The worker keeps its split until unload or eviction.

```yaml
healthCheckTimeout: 600
gpuPlacement:
  reserveMiB: 1024
  waitSeconds: 180
models:
  qwen-mtp:
    ttl: 300
    unloadTimeout: 45
    placement:
      engine: polystrata
      executable: /opt/PolyStrata/terminal/serve/server.py
      python: /opt/PolyStrata/terminal/.venv/bin/python
      path: /models/qwen-mtp.json
      context: 16384
```

At each cold start FancyLM matches HIP or CUDA ordinals to fresh PCI readings.
It prefers the least busy cards and takes the smallest split estimated to
hold the pack or GGUF, draft weights and a 32 KiB per token context allowance.
If the available cards fall short, it uses all eligible cards when the
estimated overflow fits available host RAM with 16 GiB left over. Otherwise
it tries idle reclamation and waits up to `waitSeconds`. Cache and workspace
sizes vary by engine, so verify the split under load.

In **Models → Configure → PolyStrata GPU placement**, choose **Automatic**,
**Fixed count** or **Range**. Blank VRAM uses automatic sizing. Save settings
to apply the change on the next load. Dashboard choices survive restarts
and replace the three YAML split fields together. Select **Use configured
settings** to restore the YAML defaults.

Optional overrides under `placement` work independently.

- Set `gpuCount: 3` for exactly three cards. Add `minGpuCount: 2` to
  prefer three and accept two. A count override bypasses model and RAM sizing.
- Set only `minGpuCount: 2` to keep automatic sizing with a two-card floor.
- Set `vramMiB: 29000` to require 29,000 MiB plus `reserveMiB` on each
  card. By default the two together require nearly the whole card, leaving
  up to 1 GiB for existing usage.

If discovery fails or you want to restrict devices, set
`gpuPlacement.devices.polystrata` to a map such as
`{"pci:0000:03:00.0": "3", "pci:0000:43:00.0": "2"}` using worker ordinals.

Keep the automatic layer split and match `--max-context` to `placement.context`.
For a pack with MTP use `--mtp` and `--spec` of at least 2. For strata-poly
use `--model` and include `--draft-model` for a separate draft GGUF.
Use one serving slot, absolute paths and a writable log location. Leave
GPU roles, visibility masks, replicas, lazy loading, model switching and
`user_args` unset. Keep the model ID in sync with `model_name` if strict
matching is enabled. In Docker, use `gpuPlacement.docker.polystrata` with
Python, the server dependencies, engine, pack, shards and draft files
available inside the worker. The server starts offline.

For HIP packs with MTP split across Radeon Pro V620 cards, FancyLM uses
coherent host memory and GPU stores for verification. It disables the
all-resident verification shortcut and enables stall tracing. This can
reduce throughput. If a request stalls, check the PolyStrata log for the
last verification step. Explicit profile `env` or worker environment values
for `STRATA_VERIFY_COHERENT`, `STRATA_DOORBELL_STORE`,
`STRATA_VERIFY_ALL_RESIDENT` and `STRATA_VERIFY_TRACE` take precedence.

If [PolyStrata](https://github.com/simplexai-labs/PolyStrata) already serves
the model, configure a [peer](../connectivity/remote-peers.md) instead.
For two native services on one host, run FancyLM on a different port and
use PolyStrata's default address below. In Docker, use an address reachable
from the router container. PolyStrata manages its own memory and lifetime.

```yaml
peers:
  polystrata:
    proxy: http://127.0.0.1:8080
    models: ["add .*"]
```

## Docker-managed engines

On a single Linux Docker host, `gpuPlacement.docker` selects an engine image
for all managed models using that engine, including directory-discovered
models. Engines without an entry use the local process launcher. For example:

```yaml
gpuPlacement:
  docker:
    llama.cpp:
      image: ghcr.io/ggml-org/llama.cpp:server-rocm
      volumes: ["/srv/models:/models:ro"]
      devices: [/dev/kfd, /dev/dri]
models:
  chat:
    ttl: 300
    placement:
      engine: llama.cpp
      executable: /app/llama-server
      path: /models/chat.gguf
      context: 4096
```

The [Compose quick start](../../../../README.md#run-on-demand-engines-with-docker-compose)
pulls the published `ghcr.io/thefancyrobot/fancylm:v3` router if it is missing.
Pull each engine image on the host before starting a model. Compose mounts the
Docker socket and uses `FANCYLM_DOCKER_GID` for its group ID.
Set `FANCYLM_CONFIG_FILE` to your catalog's absolute host path and
`FANCYLM_PUBLISH` to the desired host address and port (default `127.0.0.1:8080`).
Use `store.path: /app/catalog.sqlite` to keep settings and activity in the Compose volume.
If the router cannot inspect an image, check the socket group and local image tag.
The socket grants control of the daemon. Keep the router configuration and
engine images trusted. [Docker daemon security](https://docs.docker.com/engine/security/#docker-daemon-attack-surface)

The router reads GPU telemetry. A short-lived container runs the same fit
probe as the native service. The worker uses the same pinned local image,
mounts and candidate devices, plus the planner's device selection, environment
and tensor split. Both use the router's network namespace so its assigned
loopback ports work without publishing worker ports. For a custom Docker
hostname, set `FANCYLM_CONTAINER_NAME` to the router's actual container name.

`volumes` bind sources are paths on the Docker host. `placement.path`,
`executable`, `fitExecutable` and `python` are paths in the engine image.
Mount models at the same path in the router too if using dashboard directory
scanning. Engine images need Python 3 and the engine tools described above.
Recent llama.cpp images can also supply the fitter as `llama fit-params`.
For ROCm devices, FancyLM narrows `HIP_VISIBLE_DEVICES` for each fit probe
and its worker. A worker can report `ROCm0` even when assigned a different
physical card. Use the PCI address in the placement view to identify it.

For NVIDIA, set `gpus: all` on the engine entry and provide a working GPU
monitor in the router (for example, NVIDIA Container Toolkit with
`--gpus all -e NVIDIA_DRIVER_CAPABILITIES=utility` for `nvidia-smi`).
AMD hosts can supply physical VRAM readings from sysfs. Check
`GET /api/placement` if a request waits for fresh readings. An image
lookup error means the router cannot reach its daemon or the image is
missing there.

## Automatic engine selection

On a cold start, FancyLM checks configured runtimes against fresh GPU readings and probes memory before evicting an idle worker. A prepared PolyStrata binding takes priority on ROCm. CUDA prefers llama.cpp. Ordinary GGUF models use llama.cpp. OpenVINO requires a configured IR export. Select ik_llama.cpp manually. A named engine in YAML pins that runtime until overridden.

```yaml
models:
  chat:
    placement:
      engine: auto
      path: /models/chat.gguf
      context: 131072
      hybrid: auto
      mtp: auto
      ikMtp: off
```

Managed PolyStrata keeps the GGUF source. For manual profiles add `gguf: /models/chat.gguf` beside the run JSON path. Make the source visible to llama.cpp at that exact path. Set `polystrataMtp: auto` to follow the prepared profile.

Under **Context and model configuration**, set MTP separately for each engine. Automatic preserves explicit llama.cpp environment settings and otherwise leaves GGUF drafting off. To turn it on, supply an embedded head or set `draftModel` to an absolute companion GGUF path mounted in the fitter and worker. Missing drafts prevent launch. The dashboard stores changes for the next load.

For optional ik_llama.cpp, configure a named engine with `type: ik_llama.cpp`, Python 3 and `/app/llama-server` in the image. Use identical mounts and accelerator visibility to `gpuPlacement.docker.llama.cpp`. The fork uses the latter's fitter as an estimate, reserves the selected cards and enables sliding-window compression. Use single-slot generation. Estimates can differ between builds.

## Intel CPU text chat with OpenVINO

Build the pinned worker on the Docker host from the repository root with
`docker build -f docker/openvino-cpu.Containerfile -t local/fancylm-openvino:2026.5.1 .`.
Mount the complete Gemma 4 E2B IT QAT INT4 export, including tokenizers and metadata.
The router container needs access to the Docker socket. A CPU-only setup can use
the system monitor alone.

```yaml
performance:
  monitors: [{use: sysmon}]
routing: {router: {use: gpu}}
healthCheckTimeout: 150
engines:
  intel:
    type: openvino
    image: local/fancylm-openvino:2026.5.1
    volumes: ["/data/models/gemma-4-e2b-it-qat-int4-ov:/model:ro"]
models:
  gemma:
    placement:
      engine: auto
      path: /model/openvino_language_model.xml
      context: 131072
```

For a GPU model, keep its GPU monitor and llama.cpp GGUF path. Add
`openvinoPath: /model/openvino_language_model.xml` under its placement only
when the export is for the same model. You are responsible for matching
the weights. Automatic selection tries a GPU fit first, then CPU before
evicting idle GPU workers. With no fresh GPU readings it can use CPU directly.
Pin the engine in model settings to require one runtime on the next load.

Use one slot and plain text requests to `/v1/chat/completions`. Tools, images
and structured output are unsupported. The context setting caps prompt and
generation together at up to 131072 tokens. Long prompts may exhaust the worker
memory limit. A low host RAM estimate delays admission. An incompatible CPU,
export or runtime fails the probe. The worker checks a known answer before
serving and reports an error if generation emits padding. Keep OpenVINO,
GenAI and tokenizers together at 2026.5.1. Older versions produced truncated
answers in testing.

## Named Docker engines

Give each runtime a name under `engines` to use multiple images with the
same placement adapter. On a Linux AMD host, pull both images first and
mount the same GGUF at the same worker path in each image.

```yaml
engines:
  llama-rocm:
    type: llama.cpp
    image: ghcr.io/ggml-org/llama.cpp:server-rocm
    devices: [/dev/kfd, /dev/dri]
    volumes: ["/srv/models:/models:ro"]
  llama-vulkan:
    type: llama.cpp
    image: ghcr.io/ggml-org/llama.cpp:server-vulkan
    devices: [/dev/dri]
    volumes: ["/srv/models:/models:ro"]
    env: [VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json]
models:
  chat:
    placement:
      engine: llama-rocm
      executable: /app/llama-server
      path: /models/chat.gguf
      context: 4096
```

The name selects the image, mounts, devices, optional `gpus` and `env`
for both probe and worker. Model environment values take precedence.
Key any manual `gpuPlacement.devices` mapping by the runtime name.
Built-in names remain reserved and still use `gpuPlacement.docker` or
the native launcher. Unknown names fail configuration validation.

Open **Models → Local → Configure → Inference engine** to save a choice
for one model. GGUF models offer named llama.cpp runtimes. Compatible
checkpoint models offer named vLLM and SGLang runtimes. The dashboard
only selects administrator-defined names. Check the paths and image
compatibility before switching. Missing files or images fail at load time.

The choice persists in the settings database. A running worker keeps serving
until unloaded. The next cold start uses the saved choice. Select **Automatic** or **Use configured engine** to clear it. If a saved name disappears or becomes
incompatible, FancyLM uses the model's configured engine.

## Dashboard model configuration

Open **Models → Configure → Context and model configuration** for a managed
worker. Choose **128K** for 131,072 tokens or enter an exact limit.
FancyLM updates both the advertised context and the worker launch. PolyStrata
receives a private profile copy with the new `--max-context`. The original
profile stays unchanged. Check model support and available memory before
raising the limit. A larger cache can change GPU selection.

You can also set request concurrency, timeouts and, where supported,
parallel sequences. Blank fields inherit configured values. Save with all
local workers unloaded. FancyLM validates the catalog and stores the changes
in SQLite without rewriting watched files. If the catalog is busy, wait for
idle unload or unload workers in Models, then retry.

For other model fields, set a strong, separate `FANCYLM_MODEL_EDITOR_KEY`
in the router environment. Use a trusted connection with HTTPS or loopback.
Anyone with this key and dashboard access can change commands and run code
on the worker. Under **Advanced model YAML**, unlock the editor and enter
only fields for this model, for example

```yaml
description: Long-context chat
timeouts:
  keepalive: 60
```

Mappings merge and lists replace the source list. Dedicated dashboard
overrides take precedence. Clear the YAML and save while unlocked to remove
advanced overrides. Avoid putting secrets in the saved text.

### Model directories

For setup, validation, and a first request, see [Configure a local model in FancyLM](../../tutorials/configure-a-local-model.md).

Open **Models → Model directories**. Add an absolute directory on the server, select an engine, and choose **Save and scan**. Use the same button after adding or removing files. A llama.cpp directory contributes GGUF models. A vLLM or SGLang directory contributes checkpoint folders containing `config.json` and safetensors weights or an index. The corresponding engine tools must be available in the service environment. Discovered workers use a 4096-token context and one sequence. Use a YAML entry for models that need a specific executable, projector, embedding mode, or other launch settings.

The scan traverses subdirectories and recognizes file symlinks. It skips projector files and later GGUF shards. YAML models take precedence for the same artifact and engine. Removing a directory and saving updates the catalog without deleting any files. A catalog change requires local workers to finish and unload. The dashboard reports a busy catalog if you need to retry. Directory settings and the last successful scan survive restarts.

Choose **Configure** on a local model to set its display label and idle timeout. A blank field restores its configured value. The dashboard and the `name` field in `GET /v1/models` use the saved label immediately. Existing clients can keep sending the same model `id`.
