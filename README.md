# FancyLM

FancyLM serves local models through an OpenAI-compatible API and places them on the GPUs that have room. On the first request for a model, it estimates the VRAM needed for the configured context, tries a single card, then tries combinations of cards. Models can run side by side while they fit. Each worker unloads after its own idle timeout. The router and inference engines can run directly on the host. Docker is optional.

FancyLM is an MIT-licensed fork of llama-swap v279. It retains the request proxy, Playground, logs, and YAML configuration from upstream. [Upstream project at v279](https://github.com/mostlygeek/llama-swap/tree/v279) · [License](LICENSE.md)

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
| vLLM or SGLang | Local dense, unquantized Llama, Mistral, Qwen2, or Qwen3 safetensors checkpoints | A Linux Python environment with PyTorch and the selected engine. Multi-GPU workers use tensor parallelism on matching cards. |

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

Discovered models start with a 4,096-token context and one sequence. Use a YAML model entry to specify another context, a particular engine executable or Python environment, or embedding mode. A configured entry takes precedence when a scan finds the same artifact for the same engine. [GPU placement and engine configuration](docs/kb/guides/routing/gpu-placement.md)

### Inspect placement

**Models → Local** shows measured free VRAM on each physical card, estimated VRAM per worker and card, and the idle countdown. The example budgets 1 GiB of headroom per card. If memory is tight, it can unload its own idle workers. Requests wait for fresh readings and sufficient capacity up to `waitSeconds`. Active requests and streams are protected from idle unloading.

| Endpoint | Purpose |
| --- | --- |
| `GET /v1/models` | The client-facing catalog, including model IDs and display names. |
| `GET /running` | Local workers and their current states. |
| `GET /api/placement` | GPU memory readings, worker assignments, and idle timeouts. |
| `GET /api/placement/events` | Live placement snapshots as server-sent events. |
| `GET /api/model-library` | Configured server directories and the number of models found in the last scan. |
| `GET` / `PUT /api/settings/idle-timeout` | Read the configured default and saved override, or save an override with `{"seconds":120}`. Use `0` to disable idle unloading or `null` to restore `globalTTL`. |
| `PUT /api/models/settings/{model}` | Save both overrides for a local model, e.g. `{"label":"Coding assistant","seconds":120}`. Use `""` for the label or `null` for seconds to restore that field’s configured value. |

For more detail, see the [configuration reference](docs/config.example.yaml), [idle timeout guide](docs/kb/guides/model-runtime/ttl-and-unloading.md), and [performance monitoring guide](docs/kb/guides/operations/performance-monitoring.md).
