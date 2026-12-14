---
title: Dynamic GPU placement
summary: Configure a model once, choose cards from live free memory, and inspect worker assignments and idle timeouts.
category: guides
tags: [routing, gpu, placement, vram, llama.cpp, vllm, sglang]
config_keys: [engines, models.*.placement.engine, gpuPlacement, gpuPlacement.waitSeconds, gpuPlacement.idleWorkerURL, gpuPlacement.docker, models.*.placement, globalTTL, models.*.ttl]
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

The default router for managed models uses fresh physical device readings. When configuring monitors explicitly, enable idle sampling on at least one physical GPU monitor. It tries one card first, then sets of cards with sufficient headroom. A cold start holds admission until readiness, and the next start requires a newer memory sample. If capacity runs out the router may stop its own least-recently-used idle workers. Other processes contribute to measured use. External allocations can still change between sampling and engine startup.

For NVIDIA cards, placement uses the free-memory value reported by `nvidia-smi` when available. The driver can reserve part of the card even when no worker is running, so allocated VRAM and available VRAM are separate readings.

Set `waitSeconds: 0` to keep requests queued for VRAM while clients are connected. Follow-ups for the same model share its cold start. When serving slots fill, extra requests wait for a slot. Idle workers can be evicted before their TTL expires. If a model can never fit, its requests can wait indefinitely. A positive `waitSeconds` bounds the shared placement attempt and returns HTTP 503 on expiry. The default is 120 seconds.

If another worker manager shares the cards, set `gpuPlacement.idleWorkerURL` to its cooperating endpoint, for example `http://127.0.0.1:8210/idle-workers`. When local reclamation cannot make room, FancyLM sends a GET. The owner returns its idle workers oldest first, for example `[{"model":"worker-instance-token","needs":{"pci:0000:03:00.0":21500}}]`. For each worker needed to fit the request, FancyLM POSTs `{"evict":"worker-instance-token"}`. The owner must recheck the instance and active requests atomically, then return JSON `true` if it stopped the worker or `false` if it declined. Admission waits for a fresh VRAM reading. If the owner is unreachable, requests that need its memory stay queued within the configured wait.

**llama.cpp** needs matching builds of llama-server and llama-fit-params with support for device selection and memory estimates. FancyLM runs the fitter for the configured GGUF, full offload, context, batch settings, and layer split. Set `embedding: true` for an embedding server. `fitExecutable` overrides the tool location. Linux shared GGML builds with PCI device IDs support automatic mapping. If the library is unavailable, configure a one-time device map using the physical IDs on the Models page and engine device names from the same installation.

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
pulls the published `ghcr.io/thefancyrobot/fancylm:v1` router if it is missing.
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

For NVIDIA, set `gpus: all` on the engine entry and provide a working GPU
monitor in the router (for example, NVIDIA Container Toolkit with
`--gpus all -e NVIDIA_DRIVER_CAPABILITIES=utility` for `nvidia-smi`).
AMD hosts can supply physical VRAM readings from sysfs. Check
`GET /api/placement` if a request waits for fresh readings. An image
lookup error means the router cannot reach its daemon or the image is
missing there.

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
until unloaded. The next cold start uses the saved choice. Select **Use
configured engine** to clear it. If a saved name disappears or becomes
incompatible, FancyLM uses the model's configured engine.

## Dashboard model configuration

For setup, validation, and a first request, see [Configure a local model in FancyLM](../../tutorials/configure-a-local-model.md).

Open **Models → Model directories**. Add an absolute directory on the server, select an engine, and choose **Save and scan**. Use the same button after adding or removing files. A llama.cpp directory contributes GGUF models. A vLLM or SGLang directory contributes checkpoint folders containing `config.json` and safetensors weights or an index. The corresponding engine tools must be available in the service environment. Discovered workers use a 4096-token context and one sequence. Use a YAML entry for models that need a specific executable, projector, embedding mode, or other launch settings.

The scan traverses subdirectories and recognizes file symlinks. It skips projector files and later GGUF shards. YAML models take precedence for the same artifact and engine. Removing a directory and saving updates the catalog without deleting any files. A catalog change requires local workers to finish and unload. The dashboard reports a busy catalog if you need to retry. Directory settings and the last successful scan survive restarts.

Choose **Configure** on a local model to set its display label and idle timeout. A blank field restores its configured value. The dashboard and the `name` field in `GET /v1/models` use the saved label immediately. Existing clients can keep sending the same model `id`.
