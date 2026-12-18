# Run DeepSeek and Qwen4 together on four Radeon Pro V620s

[config.yaml](config.yaml) gives DeepSeek V4.1 Flash three GPUs and
Qwen4-35B-A3B one. Each worker serves one request at a time. FancyLM
chooses physical cards when each worker starts. Idle workers unload after
300 seconds and may be reclaimed under memory pressure. The counts do
not reserve specific PCI addresses while a model is stopped.

This example uses the existing FancyLM Docker router with GPU monitoring
and sibling worker containers. Merge the two engine entries and two model
entries into your catalog. Preserve the router's other settings. Replace
the host paths in the mounts if necessary. The paths inside each worker
must match its profile.

## Prepare the workers

1. Build the [Xolotl image](../xolotl-v620.md). Put all seven AtomicChat
   IQ2_XXS shards, including the matching IQ4_NL Engram shard, under
   `/srv/deepseek`. Keep the numbered filenames intact.
2. Prepare [PolyStrata and Qwen4](../../kb/guides/routing/polystrata.md).
   Put the first UD-Q4_K_XL shard and the separate Q8_0 Engram table under
   `/srv/qwen4`. Match the filenames in [qwen4.json](qwen4.json).
   The external table replaces the second shard in this layout.
   Include symlink targets in the mount or use regular files.
3. Under `/srv/polystrata`, put the PolyStrata checkout in `PolyStrata/`,
   the tokenizer in `tokenizer/`, Python 3.12 dependencies in `py312/`
   and compatible HIP libraries and their data files in `hip73/`.
   Copy `qwen4.json` to this directory. The example uses a prepared
   runtime with the opt-in patch below. FancyLM does not install it.

## Build the V620 workaround

On this host, a cached follow-up triggered a GPU page fault in
`i8m_kernel<8, 4, 64, false>`. Changing the tile size also produced a
fault. The [patch](polystrata-q8.patch) makes PolyStrata use its existing
fallback for Q8_0 prompt matrices on HIP. Other weight types and the
Q8_0 KV cache keep their original paths. The root cause remains unknown.

Use a clean [PolyStrata checkout](https://github.com/simplexai-labs/PolyStrata)
at the tested revision. From the FancyLM root, in a ROCm development
environment with CMake and Ninja, run the following commands. The tested
build used ROCm 7.2 and gfx1030.

```sh
set -e
src=/srv/polystrata/PolyStrata
patch_file="$PWD/docs/development/v620-3plus1/polystrata-q8.patch"
test "$(git -C "$src" rev-parse HEAD)" = 2bf0c4a90f829727d0f82d5ff5cb367d9da3ec96
git -C "$src" apply --check "$patch_file"
git -C "$src" apply "$patch_file"
cmake -S "$src/engine" -B build/v620-poly -G Ninja \
  -DCMAKE_BUILD_TYPE=Release -DSTRATA_BUILD_POLY=ON -DSTRATA_BUILD_TESTS=OFF \
  -DSTRATA_ENABLE_HIP=ON -DCMAKE_HIP_ARCHITECTURES=gfx1030 \
  -DSTRATA_AMD_COMMUNITY_TUNING=ON -DSTRATA_NATIVE_EXPERTS=ON \
  -DSTRATA_OWN_CPU_QUANT=ON -DSTRATA_Q6K_EXPERTS=ON
cmake --build build/v620-poly --target strata-poly poly_mmq_tiles_test -j6
STRATA_POLY_HIP_Q8_FALLBACK=1 build/v620-poly/poly_mmq_tiles_test
install -Dm755 build/v620-poly/strata-poly /srv/polystrata/v620/strata-poly
```

The matrix test covers other quantizations. Verify Q8_0 with a real
Qwen4 request as well. Setting `STRATA_POLY_HIP_Q8_FALLBACK=1` on a
stock binary has no effect. To roll back, unload the idle Qwen4 worker,
point `exe` at the original binary and remove the variable from the
profile. This can expose the original fault again.

## Verify and compare

Run `fancylm -config docs/development/v620-3plus1/config.yaml -validate`
to check the example. This does not check image contents or host mounts.
Clear conflicting GPU split overrides in Models. Start both models through
the same router. Check `/api/placement` for two ready workers on disjoint
sets of three and one cards. Confirm the Qwen4 log contains
`HIP Q8_0 prompt fallback enabled` and inspect the kernel log for new
AMDGPU page faults.

The run lasted 12 minutes and 26 seconds. It used 260 inventory items, three
follow-ups and a replay with a changed first word to force a cache miss.
Each response was limited to 160 tokens. Prefill uses uncached initial
prompts only. The context limits are configured capacities.

| Model | Context | Initial tokens | Requests | Prefill tokens/s | Decode tokens/s | Follow-up reuse |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| DeepSeek | 262,144 | 4,466 | 55 | 214.75 | 27.96 | 99.26% |
| Qwen4 | 131,072 | ~5,760 | 180 | 1,177.29 | 85.64 | 99.15% |

There were no new GPU faults, worker restarts or swap writes during the
run. Qwen4 prefill was about 47% slower than the 2,215 tokens/s measured
in an earlier unpatched run. The earlier build also had a clean run
after a crash. This test cannot rule out intermittent failures.
