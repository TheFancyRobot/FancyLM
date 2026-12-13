# Testing Changes

This project has a lot of tests that can take time to run. Reduce the time humans spend waiting for tests to finish by following these guidelines:

- Use `go test -v -run <new tests>` to quickly check new tests
- Use `make test-all` before committing changes
- Compile binaries into ./build
- When synthetic metrics data is needed follow `docs/development/synthetic-data.md`.
- Only when the user asks use `make eval-docs-agent` to score the Help page's Docs Agent against a local model after changing its system prompt, `docs/kb/` content, the MCP tool descriptions, or the docs search ranking. See `evals/docs-agent/README.md` for the tuning loop.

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
generated text and token usage. CI runs all six jobs on CPU runners before
publishing the engine-free router.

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

To check physical offload and worker placement on a Linux ROCm host with
`/dev/kfd` and `/dev/dri`, run the following after building the router.

```sh
ROCM_GPU=1 ./docker/test-integration.sh rocm
```

This mode requires a real ROCm device. It checks the peer's offload log,
then checks the worker's PCI assignment, inference and teardown.
