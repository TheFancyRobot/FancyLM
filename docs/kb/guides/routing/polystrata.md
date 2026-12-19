---
title: PolyStrata on demand
summary: Prepare weights, control GPU placement and run Qwen4 on one card alone or alongside DeepSeek.
category: guides
tags: [polystrata, mtp, gpu, placement, draft, shards]
config_keys: [gpuPlacement.docker, gpuPlacement.devices, gpuPlacement.reserveMiB, gpuPlacement.waitSeconds, models.*.placement, models.*.placement.gpuCount, models.*.placement.minGpuCount, models.*.placement.vramMiB, models.*.placement.polystrataMtp, models.*.placement.parallel]
updated: 2026-12-19
---

# PolyStrata on demand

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
   GPU settings. Clear any dashboard parallelism override above one before
   switching. The dashboard saves the selection in the model library.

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
      context: 131072
```

For a split GGUF, point the run profile at the first file, for example
`chat-00001-of-00004.gguf`. Place every numbered part in that directory.
FancyLM counts each shard once and rejects missing or empty parts. Check
both the main checkpoint and any separate draft if the worker fails to start.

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
Use absolute paths and a writable log location. Leave
GPU roles, visibility masks, replicas, lazy loading, model switching and
`user_args` unset. Keep the model ID in sync with `model_name` if strict
matching is enabled. In Docker, use `gpuPlacement.docker.polystrata` with
Python, the server dependencies, engine, pack, shards and draft files
available inside the worker. The server starts offline.

For HIP packs with MTP split across Radeon Pro V620 cards, FancyLM uses
coherent host memory and GPU stores for verification. It disables the
all-resident verification shortcut and enables stall tracing. To reduce
queue contention, it also limits HIP hardware queues (`GPU_MAX_HW_QUEUES=2`)
and disables SDMA copies (`HSA_ENABLE_SDMA=0`). This can slow prompt processing.
Setting `placement.polystrataMtp: "off"` skips these two defaults while
keeping the verification settings for packs with a prepared MTP draft.
Single-card workers, including Qwen4 in the 3+1 setup, are unaffected.
Explicit values in the run profile's `env` or worker environment take
precedence for both settings and for `STRATA_VERIFY_COHERENT`,
`STRATA_DOORBELL_STORE`, `STRATA_VERIFY_ALL_RESIDENT` and `STRATA_VERIFY_TRACE`.

If a stream ends with `HSA_STATUS_ERROR_INVALID_PACKET_FORMAT`, save the
PolyStrata log before the worker unloads. A subsequent `GPU coredump: execvp
failed` means the crash reporter also failed. After editing the profile,
unload the idle worker so the next request reads the new settings. Check
the `strata verify trace` lines for the active queue and SDMA values.

## Run Qwen4 alongside DeepSeek on four V620s

Use `gpuCount: 1`, `parallel: 1` and `context: 131072` under Qwen4's
`placement`. Give [Xolotl](xolotl.md) three GPUs. The two-slot setup
below is a separate configuration.

If a cached follow-up triggers an AMDGPU page fault in
`i8m_kernel<8, 4, 64, false>`, see the
[V620 workaround](../../../development/v620-3plus1/README.md).
It requires a patched PolyStrata binary and a manual profile. The
workaround keeps the Q8_0 KV cache and slows uncached prompt processing.
Check the worker log for `HIP Q8_0 prompt fallback enabled`.

## Run two Qwen4-35B-A3B requests on one GPU

Use a native Qwen4-35B-A3B `strata-poly` run profile and let FancyLM
start the worker on demand. Prepare the Qwen4 weights, runtime and
tokenizer with [PolyStrata's Qwen4 setup](https://github.com/simplexai-labs/PolyStrata/blob/main/docs/models/qwen4.md).
The **Install runtime** and **Prepare model** dashboard flow above is for Qwen3.8 Flash Next.

```yaml
models:
  qwen4-35b:
    ttl: 300
    placement:
      engine: polystrata
      executable: /opt/PolyStrata/terminal/serve/server.py
      python: /opt/PolyStrata/terminal/.venv/bin/python
      path: /models/qwen4/run.json
      parallel: 2
      context: 131072
      gpuCount: 1
```

In the run profile, point `exe` to `strata-poly` and set these engine
arguments, with paths and tokenizer configuration from PolyStrata setup:

```json
["--model", "/models/qwen4/Qwen4-35B-A3B-UD-Q4_K_XL-00001-of-00002.gguf",
 "--max-context", "131072", "--kv", "q8_0", "--kv-whole",
 "--no-draft", "--vram-reserve-mib", "4096"]
```

FancyLM sets the slot count from `placement.parallel` and checks that the
worker reports two slots before it serves requests. The context limit
applies to each request. Placement budgets resident KV for both batch
slots and the engine's solo sequence, plus fixed GPU allocations.
The profile uses text generation with drafting disabled. If no single GPU
can fit the reservation, choose a smaller context or use one slot.
Dashboard GPU overrides for two slots accept automatic selection or one
GPU. FancyLM ignores saved multi-GPU overrides when loading this profile.
If the model uses a separate PLE table, supply `--ple-gguf` and any
additional trunk shards as `--shard` arguments.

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

See [automatic engine selection](gpu-placement.md#automatic-engine-selection)
for runtime priority and per-model overrides.
