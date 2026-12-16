# FancyLM

FancyLM serves local models and remote peers through an OpenAI-compatible
API. On demand it can choose a compatible runtime, estimate memory for the
configured context and start a worker. Multiple models can share hardware.
When capacity runs low, queued requests wait for a fit and the router can
unload whole idle workers. Run native commands or use Docker for managed
engine images.

[Operator documentation](docs/README.md) · [Architecture](docs/development/architecture.md) · [Dashboard API](docs/kb/guides/api-integration/dashboard-api.md)

FancyLM is an MIT-licensed fork of llama-swap v279. It retains the request proxy, Playground, logs, and YAML configuration from upstream. [Upstream project at v279](https://github.com/mostlygeek/llama-swap/tree/v279) · [License](LICENSE.md)

[![Linux CI](https://github.com/TheFancyRobot/FancyLM/actions/workflows/go-ci.yml/badge.svg)](https://github.com/TheFancyRobot/FancyLM/actions/workflows/go-ci.yml)

## Install FancyLM

Download a [release archive](https://github.com/TheFancyRobot/FancyLM/releases/latest)
or choose an installation method below. Supply your own model weights and inference engine.

### Build from this checkout

Build the embedded dashboard and native executable with `make native`. On Linux,
install it as a systemd service with `sh scripts/install.sh "./build/fancylm-linux-$(go env GOARCH)"`.
The service listens on `127.0.0.1:8080` and reads `/etc/fancylm/config.yaml`.

### Install with Homebrew

Install the prebuilt release from [the FancyLM tap](https://github.com/TheFancyRobot/homebrew-fancylm).
If you already installed the source formula, uninstall it before switching to the cask.

```sh
brew tap thefancyrobot/fancylm
brew install --cask thefancyrobot/fancylm/fancylm
fancylm -version
```

To build the latest `main` from source, use `brew install --HEAD --formula thefancyrobot/fancylm/fancylm` instead.

### Run the container

The image contains the FancyLM router, its dashboard, kubeswap, and the Docker client. It starts with an empty model catalog and runs as UID 10001. Run the versioned release and open <http://127.0.0.1:8080/ui/>.

```sh
docker run --rm -p 127.0.0.1:8080:8080 ghcr.io/thefancyrobot/fancylm:v3
```

### Run on-demand engines with Docker Compose

The [Compose file](docker/compose.yaml) starts one engine-free router. Compose
pulls `ghcr.io/thefancyrobot/fancylm:v3` if it is missing locally. No source
build or native service is required. Stop the standalone example above if it
is still running.

On a Linux ROCm host, run these commands from the repository root. Replace the
example path with an absolute path to a GGUF file. Pull the separate engine
image before the first request. The router controls the host Docker daemon
through its socket, so use trusted configurations and engine images.

```sh
export FANCYLM_MODEL_FILE=/srv/models/chat.gguf
export FANCYLM_DOCKER_GID=$(stat -c %g /var/run/docker.sock)
docker pull ghcr.io/ggml-org/llama.cpp:server-rocm
docker compose -f docker/compose.yaml up -d --wait
docker compose -f docker/compose.yaml ps
```

Select `local-chat` in the [dashboard](http://127.0.0.1:8080/ui/) or send it a
request at `/v1/chat/completions`. The first request starts a separate worker
container. Five idle minutes unload it.

For an existing catalog, set `FANCYLM_CONFIG_FILE` to its absolute host path
in place of `FANCYLM_MODEL_FILE` before starting Compose. Configure
`gpuPlacement.docker` as in [the ROCm example](docker/placement.rocm.yaml)
and pull the engine images named in your catalog. Keep the socket group ID
and any host-specific paths in `docker/.env` to reuse them across restarts.
`FANCYLM_PUBLISH` defaults to `127.0.0.1:8080`. Compose keeps files under
`/app` in a named volume, including the example's SQLite database.

After a request, check `/api/placement` for the model's assigned cards and
`simulated: false`. See [GPU placement and engine image requirements](docs/kb/guides/routing/gpu-placement.md#docker-managed-engines).

To use different Docker images for different models, define
[named engines](docs/kb/guides/routing/gpu-placement.md#named-docker-engines)
in your catalog. Select a runtime under **Models → Local → Configure**.
The change takes effect on the next model load. Use **Automatic** to choose
among compatible runtimes. See [engine selection](docs/kb/guides/routing/gpu-placement.md#automatic-engine-selection)
for llama.cpp hybrid inference, optional PolyStrata and Intel CPU setup.

Manage Docker runtimes from **Models → Inference engines**. Keep this
dashboard on a trusted network. Set `FANCYLM_MODEL_EDITOR_KEY` on the router
to restrict engine changes and enable advanced model editing.

### Track model costs

Clients can read per-token prices from `/v1/models`. See
[client discovery](docs/kb/guides/operations/token-pricing.md#client-model-discovery)
for Oh My Pi setup and cache pricing.

Open **Models → Local → Configure → Token pricing** to enter USD rates
or follow a provider price. Set `priceSync.enabled: true` to match local
models automatically using median market rates. **Activity** shows request estimates
and totals by model. Saved rates and totals survive restarts. For individual
request history, keep `store.path` on persistent storage. The Compose example
uses `/app/catalog.sqlite` in its named volume.
See [token pricing](docs/kb/guides/operations/token-pricing.md)
for YAML, cache accounting and streaming responses.

### Route to a running engine

To route to an already running service, use a peer. For example, if a llama.cpp container named `backend` serves the model alias `stories` on port 8080, put both containers on the same Docker network and save this as `config.yaml`:

```yaml
peers:
  engine:
    proxy: http://backend:8080
    models: [stories]
```

```sh
docker run --rm --network model-services -p 127.0.0.1:8080:8080 \
  -v "$PWD/config.yaml:/etc/fancylm/config/config.yaml:ro" ghcr.io/thefancyrobot/fancylm:v3
```

Use the network name you assigned to the backend. Clients select `engine/stories`. On Kubernetes the chart can also launch a separately configured backend pod on demand. [Helm installation and model configuration](cmd/kubeswap/chart/README.md)

For development, `./docker/build-container.sh` builds the checkout as
`ghcr.io/thefancyrobot/fancylm:latest`. Run `./docker/test-integration.sh cpu`
or choose `rocm`, `cuda`, `vulkan`, `intel` or `vllm`. The
[container tests](docs/development/testing.md#container-integration-tests)
use separate engine containers on GitHub-hosted CPU runners. To check physical
GPU selection, inference and teardown on Linux, run
`CUDA_GPU=1 ./docker/test-integration.sh cuda` for NVIDIA,
`VULKAN_GPU=1 ./docker/test-integration.sh vulkan` for Mesa RADV, or
`ROCM_GPU=1 ./docker/test-integration.sh rocm` for ROCm. See the
[hardware requirements and CUDA VRAM results](docs/development/testing.md#physical-nvidia-gpu-test).

## Try it without a GPU

The demo runs CPU test workers and simulates two 8 GiB GPUs. It needs GNU Make, Go (version specified in `go.mod`), Node.js 24 with npm, and Python 3. No model downloads are needed. [Demo configuration](docs/fancylm-demo.yaml)

```sh
git clone https://github.com/TheFancyRobot/FancyLM.git
cd FancyLM
make demo
```

Open the [local dashboard](http://127.0.0.1:8011/ui/) and choose **Models → Local**. From a second terminal, send a chat request to `large-chat`, the 12 GiB demo model. You can also send the request from the Playground.

```sh
curl -sS http://127.0.0.1:8011/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"large-chat","messages":[{"role":"user","content":"Hello"}]}'
```

For an OpenAI-compatible client, use `http://127.0.0.1:8011/v1` as the base URL and `large-chat` as the model ID. The model row shows both card assignments and the estimated allocation on each. After 30 seconds without another request, the worker stops and both simulated cards return to 8 GiB free. To try single-card placement, request `small-chat` or `small-code`. Each uses 4 GiB and inherits the demo’s 60-second idle timeout. Stop the demo with Ctrl+C before reusing its ports.

## Serve models on real GPUs

Build FancyLM with `make native`. The dashboard is embedded in the binary. Install Python 3 and the inference engine on the GPU host, and give the service account read access to the model files and GPU telemetry.

| Engine | Model files | Runtime requirements |
| --- | --- | --- |
| llama.cpp | GGUF | Matching `llama-server` and `llama-fit-params` builds with device selection and memory estimation. |
| [Xolotl](docs/kb/guides/routing/xolotl.md) | DeepSeek V4.1 Flash GGUF | Prepared run profile or a [Docker worker with the Xolotl packer](docs/development/xolotl-v620.md). |
| vLLM or SGLang | Local dense, unquantized Llama, Mistral, Qwen2, or Qwen3 safetensors checkpoints | A Linux Python environment with PyTorch and the selected engine. Multi-GPU workers use tensor parallelism on matching cards. |

For an optional runtime, check its artifact and hardware requirements first.
[PolyStrata](docs/kb/guides/routing/polystrata.md)
uses a prepared model and runtime. ik_llama.cpp requires a named Docker
engine and explicit selection. For CPU-only text chat, see
[OpenVINO](docs/kb/guides/routing/openvino.md).

Directory-discovered workers use the service’s environment to find `llama-server` or `python3`. If Python engines live in separate virtual environments, a YAML model entry can select the interpreter with `placement.python`.

To manage models from the dashboard, start with an empty catalog. Save this as `config.yaml` in the directory where you will run FancyLM. The SQLite file holds the catalog settings and activity history.

```yaml
startPort: 18100
globalTTL: 300
routing:
  router:
    use: gpu
gpuPlacement:
  reserveMiB: 1024
  waitSeconds: 120
store:
  path: ./fancylm.sqlite
models: {}
```

On Linux x86-64, validate the configuration and start the server with the following commands. Other platforms use their OS and architecture in the binary name.

```sh
./build/fancylm-linux-amd64 -config config.yaml -validate
./build/fancylm-linux-amd64 -config config.yaml -listen 127.0.0.1:8011
```

To open the dashboard from another machine, replace `127.0.0.1` with the server’s LAN IP in both the listen address and the dashboard URL. When running alongside another instance, choose a free listener port, a separate worker port range beginning at `startPort`, and a separate database. [API key configuration](docs/kb/guides/api-integration/api-keys-and-auth.md)

### Add and configure models

For a complete walkthrough, see [Configure a local model in FancyLM](docs/kb/tutorials/configure-a-local-model.md).

1. Open **Models → Model directories**. Add one or more absolute paths **on the server**, select an engine for each directory, then choose **Save and scan**. Scanning registers matching files without loading weights. Use the same button to pick up files added or removed later. If a change would replace the active catalog while a worker is in use or still resident, retry after it unloads.
2. Select **Configure** beside a local model. Its **model label** appears in the dashboard and the `name` field of `GET /v1/models`. Clients keep sending the stable `id` in the request’s `model` field, even after a rename.
3. Local models unload after 300 idle seconds by default. Change the default in **Settings → Inference** or set a model’s **idle timeout** under **Configure**. Enter `0` to disable idle unloading, or clear the field to restore the configured value. Directories, labels, and timeout overrides survive a restart.

Discovered models start with a 4,096-token context and one sequence. Set the context and supported parallelism under **Configure → Context and model configuration** with local workers unloaded. Use YAML for custom executables, Python environments or embedding mode. A configured entry takes precedence when a scan finds the same artifact for the same engine. [GPU placement and engine configuration](docs/kb/guides/routing/gpu-placement.md)

### Inspect placement

**Models → Local** shows measured free VRAM on each physical card, estimated VRAM per worker and card, and the idle countdown. The example budgets 1 GiB of headroom per card. If memory is tight, it can unload its own idle workers. Requests wait for fresh readings and sufficient capacity up to `waitSeconds`. Set it to `0` to wait as long as a client remains connected. Follow-ups share the model load and queue when its serving slots are busy. Active requests and streams are protected from idle unloading.

| Endpoint | Purpose |
| --- | --- |
| `GET /v1/models` | Client catalog with stable IDs, display names, capabilities and available per-token prices. |
| `GET /api/engines` and `GET /api/polystrata` | Configured engine images, installation status and model preparation. |
| `GET` / `PUT /api/models/configuration/{model}` | Inspect or replace per-model launch overrides. |
| `GET /running` | Local workers and their current states. |
| `GET /api/placement` | GPU memory readings, worker assignments, and idle timeouts. |
| `GET /api/placement/events` | Live placement snapshots as server-sent events. |
| `GET /api/model-library` | Configured server directories and the number of models found in the last scan. |
| `GET` / `PUT /api/settings/idle-timeout` | Read the configured default and saved override, or save an override with `{"seconds":120}`. Use `0` to disable idle unloading or `null` to restore `globalTTL`. |
| `PUT /api/models/settings/{model}` | Save both overrides for a local model, e.g. `{"label":"Coding assistant","seconds":120}`. Use `""` for the label or `null` for seconds to restore that field’s configured value. |

For more detail, see the [configuration reference](docs/config.example.yaml), [idle timeout guide](docs/kb/guides/model-runtime/ttl-and-unloading.md), and [performance monitoring guide](docs/kb/guides/operations/performance-monitoring.md).
