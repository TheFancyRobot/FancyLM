---
title: Configure a local model in FancyLM
summary: Register a local model from the dashboard or YAML, verify the first request, and distinguish placement, loading, and prompt processing delays.
category: tutorials
tags: [configuration, models, dashboard, gguf, llama.cpp, gpu, verification, troubleshooting]
config_keys: [models.*.placement, models.*.name, models.*.env, models.*.ttl, models.*.cmd, models.*.checkEndpoint, healthCheckTimeout, gpuPlacement]
updated: 2026-12-14
---

# Configure a local model in FancyLM

Start with the model files and a compatible inference engine on the host running FancyLM. For a fresh install, see [Serve models on real GPUs](../../../README.md#serve-models-on-real-gpus).

| Choose this setup | When to use it |
| --- | --- |
| Scan a model directory | The model works with the service's default engine installation, a 4,096-token context, and one sequence. |
| Add a managed YAML entry | You need a specific runtime, a longer context, image inputs, or embeddings. FancyLM assigns GPUs and starts the worker. |
| Define a worker command | Your deployment already uses explicit `cmd` entries and you need to control the launch command and resource allocation. See [Writing the model command](../guides/model-runtime/writing-cmd.md). |

## 1. Check the model files and runtime

- Use paths that the FancyLM service account can read. If FancyLM runs in a container, use the absolute paths as seen inside that container and mount the model files there.
- For llama.cpp, use the GGUF file. For a split GGUF, keep all shards together and point to the `00001` shard. A vision model may also need its matching projector, typically named `mmproj-…gguf`.
- For managed GPU placement with llama.cpp, check that matching `llama-server` and `llama-fit-params` builds are available. For vLLM or SGLang, check the supported checkpoint formats and Python environment in the [GPU placement guide](../guides/routing/gpu-placement.md).

## 2. Register the model

### From the dashboard

1. Open **Models → Model directories** and add the absolute path to the directory containing the model files.
2. Select the engine for that directory and choose **Save and scan**. FancyLM registers what it finds. Weights load on the first request.
3. Find the model in **Models → Local**. Use **Configure** to set its label, idle timeout, prices and engine choice. To change context, open **Context and model configuration** and save with local workers unloaded. A blank override restores the configured value.

If the catalog is busy, wait for requests to finish and resident workers to unload, then scan again. Once a scan succeeds, the catalog persists across restarts. When scanned and YAML entries refer to the same file and engine, FancyLM uses the YAML entry.

### From YAML

Add the entry under the existing `models:` mapping. Replace the example paths with the model file and runtime installed on your server. This example registers a text-only SmolLM2 GGUF with managed GPU placement.

```yaml
models:
  local/smollm2:
    name: SmolLM2 chat
    ttl: 300
    placement:
      engine: llama.cpp
      path: /models/smollm2-1.7b-instruct-q4_k_m.gguf
      executable: /opt/llama/bin/llama-server
      fitExecutable: /opt/llama/bin/llama-fit-params
      context: 4096
      parallel: 1
```

`local/smollm2` is the ID clients send. `name` sets its display name, and `ttl` is the number of idle seconds before unload. `placement.context` sets the context used for sizing and launch. Start with one sequence and a context that fits your workload. Larger contexts and more concurrent sequences can increase VRAM demand. Managed placement requires live GPU telemetry even when no model is running.

For a llama.cpp vision worker that needs an explicit projector, add its absolute path in the model's `env` list as `LLAMA_ARG_MMPROJ=/models/mmproj-for-your-model.gguf`. For a llama.cpp embedding worker, set `placement.embedding: true` in that model entry and use `/v1/embeddings` to test it. The installed inference engine determines which inputs and endpoints the model supports.

Validate the complete candidate config before activating it. Use the executable and config sources from your deployment. This example assumes `fancylm` is on your `PATH`.

```sh
fancylm -config config.yaml -validate
```

Validation checks the configuration. Model files, GPU fit, and readiness are verified on a live request. Keep a copy of the previous config. Apply the change through your service's normal reload procedure when requests have drained. For a directly launched process, use `kill -HUP "$FANCYLM_PID"` with the PID of the running router. A process started with `-watch-config` detects config changes automatically. After reloading, check the router log for `configuration reloaded`.

## 3. Verify the first request

Use the address of the running router. If your server requires a key, include the configured `Authorization: Bearer …` header on the API requests below. [API authentication](../guides/api-integration/api-keys-and-auth.md)

```sh
base_url=http://127.0.0.1:8011
curl -fsS "$base_url/v1/models"
```

Copy the exact `id` returned by the catalog, especially for a directory-scanned model. Send a short chat request with a small output limit and check that the response contains a completion.

```sh
curl --fail-with-body "$base_url/v1/chat/completions" \
  -H 'Content-Type: application/json' \
  -d '{"model":"local/smollm2","messages":[{"role":"user","content":"What is 2 + 2?"}],"max_tokens":32}'
```

For an embedding model, send `{"model":"<id>","input":"example text"}` to `POST /v1/embeddings` and look for an embedding vector in the response. Set an OpenAI-compatible client's base URL to the router address followed by `/v1`, and use the same catalog ID in its model selector.

## 4. Diagnose the first load

While the first request is pending, use **Models → Local**, `GET /running`, and `GET /api/placement` to see worker state and GPU assignments. Use the upstream stream on the **Logs** page to see what the engine reports. To follow one model in a terminal, keep this open while the first request runs.

```sh
curl -N "$base_url/logs/stream/local/smollm2"
```

| What you see | What to check |
| --- | --- |
| The model is absent from `/v1/models` | Check the scan result or reload log, then the path, engine, and exact model ID. |
| Placement waits before launching a worker | Check fresh GPU readings, free VRAM, the context and sequence count, and `gpuPlacement.waitSeconds`. |
| The worker is `starting` | Look for a missing file or library, a memory allocation error, or active weight loading in the upstream logs. |
| The worker exits after a readiness timeout | Check the upstream readiness endpoint and logs. `healthCheckTimeout` controls how long FancyLM waits for readiness. |
| The worker is `ready` and the first generated token is still delayed | A long prompt can spend time in prompt processing. Compare the long request with a short prompt on the same loaded worker. |

Catalog listing, worker readiness, and generation are separate checks. For a slow start, record the time from worker launch to readiness separately from the time spent processing the prompt and generating a response. [More model startup checks](../guides/model-runtime/troubleshooting-model-wont-load.md)

## 5. Remove or roll back an entry

For a scanned catalog, remove the directory from **Model directories** and scan again. That removes its discovered entries from the catalog and preserves the files. For a YAML entry, remove the entry or restore the previous configuration, validate, and reload. If the file is still in a scanned directory, the scan can register it again. Check `/v1/models` before retiring a model file and account for other entries or services that use the same weights.
