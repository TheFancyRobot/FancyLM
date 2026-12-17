# Building a local Xolotl worker for Radeon Pro V620

This recipe packages an existing Linux x86-64 HIP build. It requires an
operator-supplied executable. FancyLM does not compile GPU kernels or
download model weights. Keep the router and worker images separate.

The tested checkout was Xolotl revision `129e13fb3`. Our local gfx1030
build of `strata-dsv41` used a HIP copy in place of inline CUDA assembly
in `native_mmvq.cu` and omitted the CUDA-only exl3_gemv, fused_gr,
iq_kernels and expert_keep objects. We tested the HIP DeepSeek path with
AtomicChat IQ2_XXS and IQ4_NL Engram. The results do not establish
numerical parity with Xolotl's separate CUDA implementation.

## Image inputs

From the FancyLM checkout, set `XROOT` to your prepared Xolotl checkout.
Keep the source tree's `serve`, `strata_cli`, `strata_control` and `tools`
directories together. The server imports `tools/strata_tokenizer.py` only
when loading a real tokenizer. Supply these additional files under `XROOT`.

- `build-v620/strata-dsv41` is the executable built for gfx1030.
- `hip73/` holds the compatible HIP shared libraries and their data files.
- `py312/` holds the Python 3.12 server dependencies.
- `fancylm.json` is the worker template. For direct GGUF preparation use
  the following settings on the tested 24-core host.

```json
{
  "arch": "deepseek41",
  "backend": "hip",
  "exe": "/xolotl/build-v620/strata-dsv41",
  "cwd": "/xolotl",
  "gpu_order": "as_given",
  "args": [
    "--pack", "/xolotl/pack", "--max-context", "262144", "--eos", "1",
    "--vision", "off", "--dspark", "none", "--cpu-threads", "24",
    "--reserve-mib", "2048", "--prefill-chunk", "2048", "--profile-readonly"
  ],
  "env": {"HSA_ENABLE_SDMA": "0"},
  "log": "/tmp/deepseek-xolotl.log",
  "engine_ready_s": 1500,
  "engine_silence_s": 120
}
```

```sh
docker build -f docker/xolotl.Containerfile -t local/xolotl:129e13f-gfx1030 "$XROOT"
```

Use the [Xolotl placement example](../kb/guides/routing/xolotl.md).
The probe and worker each generate the metadata pack in a private temporary
directory. FancyLM supplies the pack and tokenizer paths, model ID and
configured context. Updating a local build requires rebuilding the image.
The dashboard's image update action pulls from a registry.

## Choose a GPU split

The standalone example uses four cards. For concurrent serving, use the
[three-card DeepSeek and one-card Qwen4 setup](v620-3plus1/README.md).
It uses the same Xolotl worker image and a separate PolyStrata worker.

## Verify placement and prefix reuse

Check the four PCI entries under `/api/placement`, then the worker's
`/tmp/deepseek-xolotl.log`. The engine prints the layer range on each GPU,
CPU expert bytes and the number of reused and newly read tokens. Use a
fresh 2,630-token prompt, then a 1,593-token conversation with three
follow-ups. Send the complete history on each turn. Change the first word
and replay the last turn to measure the cache miss. Exclude cold start
from the prefill rate. On this host the original comparison measured
176 tokens/s prefill and 28.7 tokens/s generation on the long prompt.
The fourth turn reused 1,919 tokens and read 27.
