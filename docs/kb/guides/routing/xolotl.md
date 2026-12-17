---
title: Xolotl for DeepSeek V4.1 Flash
summary: Run a DeepSeek GGUF pack on demand, choose Xolotl in Models and check GPU placement and prefix reuse.
category: guides
tags: [xolotl, deepseek, gguf, gpu, hip, placement]
config_keys: [gpuPlacement.docker, gpuPlacement.devices, models.*.placement.engine, models.*.placement.path, models.*.placement.context, models.*.placement.gpuCount, models.*.placement.minGpuCount, models.*.placement.vramMiB]
updated: 2026-12-17
---

# Xolotl for DeepSeek V4.1 Flash

Use a compatible [Xolotl](https://github.com/Indras-Mirror/Xolotl) build.
The router starts one offline text slot on demand. It supplies the port and
GPU ordinals, tracks usage and unloads the worker when its TTL expires.

## Use existing shards

Configure a worker image built for your GPUs. Replace the example image
and mount with your local values. The worker needs Python 3, Xolotl's
dependencies, GPU libraries, `/xolotl/serve/server.py`,
`/xolotl/tools/dsv41/pack_gguf.py` and a working `/xolotl/fancylm.json`.
The profile must use `arch: deepseek41` and include the engine executable,
`--pack` and `--max-context`. Keep layer splitting automatic.

```yaml
healthCheckTimeout: 600
gpuPlacement:
  docker:
    xolotl:
      image: local/xolotl:129e13f-gfx1030
      devices: [/dev/kfd, /dev/dri]
      volumes: ["/srv/deepseek:/models:ro"]
models:
  deepseek-flash:
    ttl: 300
    placement:
      engine: xolotl
      path: /models/DeepSeek-V4.1-Flash-1214-GSQ-RCO-IQ2_XXS-00001-of-00007.gguf
      context: 262144
      gpuCount: 4
```

For an existing single-slot llama.cpp entry, mount the shard directory or
each shard individually. Keep the first shard at the same worker path.
You can edit the Xolotl GPU split while the engine selector shows
**Automatic**. Saving the split leaves the engine selection unchanged.

Open **Models → Inference engines → xolotl** and
configure the associated model. Select **xolotl** and save. Restore the
configured engine to switch back. The selector recognizes split
`DeepSeek-V4.1-Flash-…-00001-of-….gguf` files. Each cold start prepares
temporary metadata from the numbered shards. No weights are downloaded.

## Use a prepared profile

For Docker or native deployment, set `placement.path` to the run JSON and
`placement.executable` to the absolute server.py path. Match the profile's
context. The pack's `ds4.txt` must point to the shards inside the worker.
An optional `placement.gguf` enables the same llama.cpp fallback as a
[PolyStrata profile](polystrata.md). Omit it to pin Xolotl.

Remove `gpuCount` for automatic sizing. FancyLM excludes on-demand Engram
embedding tables and checks tensor offsets against the mounted files.
A missing or truncated shard blocks launch even with a fixed count.
Use **Configure → Xolotl GPU placement** for a range or a per-card VRAM
override. Check `gpuPlacement.devices.xolotl` if GPU discovery fails.

On four Radeon Pro V620s, prefill stalled with idle GPUs until we used
`HSA_ENABLE_SDMA=0` in the profile environment and `--prefill-chunk 2048`.
Inspect worker logs for prompt progress and reused tokens. A nonzero
`engine_silence_s` bounds the wait for engine output.

## Share four V620s with Qwen4

Set DeepSeek's `placement.gpuCount` to 3 and keep its 262,144-token
context. Set [Qwen4](polystrata.md) to one GPU and 131,072 tokens.
Use `placement.parallel: 1` for both models. Clear saved split overrides
in Models. Check `/api/placement` while both workers are ready to verify
the counts and ensure the PCI addresses do not overlap.

The [3+1 example](../../../development/v620-3plus1/README.md) includes
both model entries, an optional PolyStrata HIP patch and measurements
for cached follow-ups and fresh prompts.
