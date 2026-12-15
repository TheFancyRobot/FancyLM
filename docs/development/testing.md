# Testing Changes

This project has a lot of tests that can take time to run. Reduce the time humans spend waiting for tests to finish by following these guidelines:

- Use `go test -v -run <new tests>` to quickly check new tests
- Use `make test-all` before committing changes
- Compile binaries into ./build
- When synthetic metrics data is needed follow `docs/development/synthetic-data.md`.
- Only when the user asks use `make eval-docs-agent` to score the Help page's Docs Agent against a local model after changing its system prompt, `docs/kb/` content, the MCP tool descriptions, or the docs search ranking. See `evals/docs-agent/README.md` for the tuning loop.

## Pull request and release checks

Pull requests targeting `main` and pushes to `main` run Linux and UI tests,
a Semgrep source scan and all six container integration jobs on standard
GitHub-hosted runners. Review scan findings in the Security Review job log.
Schema validation also runs when its inputs change. Each container job
builds a router image locally on its runner for testing. You can run
individual test workflows manually from GitHub Actions.

Pushing a `vNNN` tag runs Linux, Windows, UI, schema and all six container
checks against the tagged commit. Once they pass, CI publishes the versioned
image, updates `:latest`, publishes the Helm chart and then runs GoReleaser.
Manual releases run the same checks. The Release workflow publishes only
binaries and the Homebrew cask on a manual run. The chart workflow publishes
only the versioned image and chart. Neither manual run updates `:latest`.

## Container integration tests

On a Linux x86-64 Docker host, build the router once from the repository root
and select a test. The tests require Bash, curl, jq, Python 3, sha256sum and
access to the Docker socket. Use a trusted checkout on a test host.

```sh
./docker/build-container.sh
./docker/test-integration.sh vulkan
```

Each job starts the router offline, checks for bundled engines and models,
then routes a completion to a separate upstream server. The tests require
generated text and token usage. CI runs all six jobs on GitHub-hosted
Ubuntu CPU runners before publishing the engine-free router.

| Argument | What the peer test exercises |
| --- | --- |
| `cpu` | llama.cpp CPU inference |
| `rocm` | ROCm build of llama.cpp with CPU inference |
| `cuda` | CUDA build of llama.cpp with its CUDA library loaded and CPU inference |
| `vulkan` | Vulkan layer offload through Mesa's software driver (Lavapipe) |
| `intel` | Intel OpenVINO layer offload to its CPU device |
| `vllm` | vLLM's CPU server with a local SmolLM2-135M checkpoint |

The five llama.cpp jobs also run the on-demand worker tests with a tiny
GGUF and simulated card capacities. The vLLM job tests the OpenAI-compatible
peer API. It downloads a separate safetensors checkpoint and verifies the
files against `docker/smollm2-135m.sha256` before starting the server offline.

### Physical NVIDIA GPU test

On a Linux x86-64 host, install the NVIDIA driver and configure Docker with
the [NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/sample-workload.html).
Verify that `nvidia-smi` sees the card on the host. Build the router image
from the checkout, then run:

```sh
CUDA_GPU=1 ./docker/test-integration.sh cuda
```

The test runs the router and llama.cpp in separate containers. It checks
CUDA layer offload in both the peer and the on-demand worker, matches the
worker's PCI address to the placement plan, and exercises inference, idle
unload, reload, and crash cleanup. It prints the placement estimate and the
worker's measured GPU memory at startup and after inference. The default
`cuda` invocation runs CPU inference with the CUDA libraries loaded.

#### CUDA VRAM measurements

On December 13, 2026, FancyLM `a86f3b1` and the pinned llama.cpp CUDA image
ran on an NVIDIA RTX 2000 Ada Generation (16,380 MiB, driver 620.85.02).
The tiny `stories260K.gguf` fixture at 256 tokens was estimated at **5 MiB**
while `nvidia-smi` attributed **114 MiB** to the worker process. The test
reports both numbers as diagnostics.

For the larger models, the estimate came from `/api/placement` after a
cold start. The observed peak is whole-device VRAM sampled every 100 ms
from startup through a short warm-up and generation with prompts filling
about 75% of each slot's context. The tests used the default 512-token
batch and microbatch. Usage was 0 MiB before startup and after unload in
each case. The files came from pinned revisions of
[Qwen2.5 0.5B Instruct GGUF](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/tree/9217f5db79a29953eb74d5343926648285ec7e67) and
[Qwen2.5 7B Instruct GGUF](https://huggingface.co/Qwen/Qwen2.5-7B-Instruct-GGUF/tree/bb5d59e06d9551d752d08b292a50eb208b07ab1f).

| Model | Context per slot | Slots | Estimate (MiB) | Observed peak (MiB) |
| --- | ---: | ---: | ---: | ---: |
| 0.5B Q4_K_M | 4,096 | 1 | 731 | 574 |
| 0.5B Q8_0 | 4,096 | 1 | 858 | 702 |
| 0.5B Q4_K_M | 16,384 | 1 | 887 | 730 |
| 7B Q4_K_M | 4,096 | 1 | 4,724 | 4,660 |
| 7B Q4_K_M | 16,384 | 1 | 5,408 | 5,344 |
| 7B Q4_K_M | 32,768 | 1 | 6,320 | 6,256 |
| 7B Q4_K_M | 16,384 | 2 | 6,304 | 6,240 |

The estimates exceeded the observed peaks by 64–157 MiB in these Qwen runs.
The tiny fixture shows how far a placement estimate can fall below worker
VRAM for a small model.
FancyLM reserves 1,024 MiB per card by default when checking capacity.

On December 14, a development build added a 128 MiB CUDA runtime allowance
to the admission estimate and sampled each worker's process memory at
readiness. A rerun on the same hardware separated these readings from the
whole-device peak during inference.

| Model | Context | Admission estimate (MiB) | Worker at load (MiB) | Observed device peak (MiB) |
| --- | ---: | ---: | ---: | ---: |
| `stories260K.gguf` | 256 | 133 | 94 | 126 |
| 0.5B Q4_K_M | 4,096 | 859 | 564 | 574 |
| 0.5B Q8_0 | 4,096 | 986 | 692 | 702 |
| 0.5B Q4_K_M | 16,384 | 1,015 | 720 | 730 |

The tiny worker grew from 94 MiB at readiness to 114 MiB after the
integration test's two short completions. The readiness reading captures
the allocated compute buffers and runtime memory at that point in time.

#### Standalone versus server fitting

On the same RTX 2000 Ada, llama.cpp build `a48159cd9` produced different
compute estimates for the same GGUF, context, batch, microbatch and device.
To compare them, run `llama fit-params --fit-print on` in the CUDA engine
image. Start `llama-server` in a separate CUDA container with the same
model and options, plus `--fit on --log-jsonl -lv 4`. Its first
`fit_memory_breakdown` record is the server's dry-run projection. It
logs another breakdown with the actual allocations when it stops.

| Model | Context | Batch and microbatch | Standalone compute (MiB) | Server fit compute (MiB) | Allocated compute (MiB) | Device peak (MiB) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Qwen 0.5B Q4_K_M | 4,096 | 128 | 76 | 9 | 9 | 548 |
| Qwen 0.5B Q4_K_M | 4,096 | 512 | 307 | 39 | 39 | 574 |
| Qwen 0.5B Q4_K_M | 4,096 | 1,024 | 615 | 79 | 79 | 616 |
| TinyLlama 1.1B Q4_K_M | 2,048 | 512 | 80 | 51 | 51 | 808 |
| Qwen 7B Q4_K_M | 4,096 | 512 | 329 | 143 | 143 | 4,660 |
| Qwen 7B Q4_K_M | 4,096 | 1,024 | 658 | 286 | 286 | 4,814 |

The standalone fitter uses a generic output count. The server sets an
output limit based on its serving settings before fitting the graph,
which changes the space needed for vocabulary logits. For these six
runs, adding 128 MiB to the server's weights, KV and compute projection
landed within 16 MiB of the observed peak. The 7B run at microbatch 1,024
still used 8 MiB more than that projection. The stock CUDA engine used
for these measurements supplies the standalone fitter.
See [llama.cpp's output-limit discussion](https://github.com/ggml-org/llama.cpp/issues/23527)
and the [server's fitting setup](https://github.com/ggml-org/llama.cpp/blob/a48159cd9903ccaaa585f393ec086a0a921d89b5/tools/server/server-context.cpp#L1243-L1255).

Available VRAM is a separate measurement. With no worker active,
`nvidia-smi` reported 16,380 MiB total, 0 MiB allocated, and 15,999 MiB
free on this card. Placement uses the reported free value so it accounts
for driver-reserved memory before applying the configured headroom.

#### Trying the server fitter prototype

Build an engine image with the local `--fit-server-print` patch. The image
combines the pinned CUDA server with a fitter that uses the server's text
completion output limits.

```sh
docker build -f docker/llama-server-fit.Dockerfile -t fancylm:llama-server-fit-prototype .
```

The build checks that server `config.ini` settings for embeddings and
speculative decoding, and GGUF decision-model metadata, trigger fallback.

Use that image in a [Docker-managed engine](../kb/guides/routing/gpu-placement.md#docker-managed-engines)
with `gpus: all`. For single-card CUDA chat, the router checks the fitter's
help output for the new option. The output uses the same numeric columns
as `--fit-print on`. Stock images, other workloads and unsupported
settings use the standard fitter. The router still checks live free VRAM
and reserves headroom before launching the worker.

#### Physical CUDA near-capacity test

Run this separately from the CUDA smoke test on an idle NVIDIA card with at
least 9,000 MiB free. The test uses a CUDA container to hold most of the
remaining VRAM while it runs. Set `CUDA_TEST_GPU` to an NVIDIA index or UUID
to choose the GPU, which defaults to index `0`.

Build the patched engine above and pull the stock engine listed under `cuda`
in `docker/test-integration.sh`. Then run:

```sh
CUDA_FIT_IMAGE=fancylm:llama-server-fit-prototype ./docker/test-integration.sh cuda-capacity
```

`IMAGE` selects the router image, with `ghcr.io/thefancyrobot/fancylm:latest`
as the default. The first run downloads about 5 GB of pinned GGUF files
and checks their SHA-256 digests. Set `CUDA_CAPACITY_MODELS` to a directory
to reuse the verified downloads across runs.

On Myrtle, a Qwen2.5 7B Q4_K_M worker with a 32K context stayed resident.
A separate CUDA test container adjusted free VRAM. A second router tried
to start Qwen2.5 0.5B Q4_K_M at 4K with a 1,024-token batch and microbatch.
Each attempt kept the default 1,024 MiB reserve.

| Free VRAM | Budget after reserve | Fitter | Estimate | Outcome |
| ---: | ---: | --- | ---: | --- |
| 1,800 MiB | 776 MiB | Stock | 1,167 MiB | Queued, then HTTP 503 when the wait expired |
| 1,800 MiB | 776 MiB | Patched image with speculation in `config.ini` | Stock fallback | Queued, then HTTP 503 when the wait expired |
| 1,800 MiB | 776 MiB | Server prototype | 631 MiB | Admitted, measured 604 MiB at load |
| 1,450 MiB | 426 MiB | Server prototype | 631 MiB | Queued, then HTTP 503 when the wait expired |

Both models served completions while resident. The 7B worker kept the
same container through all queue cases. Free VRAM returned to 15,999 MiB
after all test containers stopped.

### Physical AMD GPU tests

After building the router, choose a local hardware test. Both use a tiny
model and disposable containers with their own configuration. They check
the peer's layer offload, the worker's physical PCI assignment, inference
and teardown.

For Vulkan, Docker needs access to `/dev/dri` and an AMD GPU supported by
Mesa RADV. The pinned engine image supplies the Vulkan driver.

```sh
VULKAN_GPU=1 ./docker/test-integration.sh vulkan
```

The test reads `docker logs` to check that the worker offloaded layers to
the RADV device and PCI address that FancyLM selected. If no supported
AMD device is visible, the test fails. Leave
`VULKAN_GPU` unset to use the software Vulkan path that runs in CI.

For ROCm, Docker needs access to both `/dev/kfd` and `/dev/dri`.

```sh
ROCM_GPU=1 ./docker/test-integration.sh rocm
```
