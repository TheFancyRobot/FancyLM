---
title: OpenVINO on Intel CPUs
summary: Serve the supported Gemma export on CPU or use it when the GPU copy cannot fit.
category: guides
tags: [openvino, intel, cpu, gemma, placement]
config_keys: [engines, models.*.placement.engine, models.*.placement.openvinoPath, models.*.placement.context]
updated: 2026-12-14
---

# OpenVINO on Intel CPUs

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

A managed Qwen PolyStrata binding cannot use the Gemma CPU export. Keep
those models under separate IDs. When a client disconnects during generation,
the worker checks the connection at token boundaries and cancels the request.
A stalled socket write times out after 30 seconds.

See [automatic engine selection](gpu-placement.md#automatic-engine-selection)
for runtime priority and per-model overrides.
