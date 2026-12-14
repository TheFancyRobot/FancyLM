---
title: Building the unified FancyLM image
summary: How the unified image is assembled from per-project Dockerfiles, how to build it and select the source revision, add an engine, and verify kubeswap is inside.
category: guides
tags: [kubeswap, unified-image, docker, build, llama-server, sd-server, whisper, audiocpp, custom-engine]
updated: 2026-12-14
---

# Building the unified FancyLM image

The [Compose quick start](../../../../README.md#run-on-demand-engines-with-docker-compose)
uses the versioned engine-free FancyLM router image. To build the router from
source for development, run `./docker/build-container.sh`. The optional
unified build below bundles several engines. To use it as a Kubernetes
backend, load the resulting image onto the nodes that will run the backend pods.

## The three flavours

From `docker/unified/`:

```bash
./build-image.sh --vulkan    # AMD and other Vulkan hardware (amd64)
./build-image.sh --cuda      # NVIDIA Pascal-Ada, CUDA 12 (amd64)
./build-image.sh --cuda13    # NVIDIA Turing-Blackwell, CUDA 13 (amd64, arm64)
```

Pick the flavour your GPU needs; a CPU-only fleet runs any of them (Vulkan
is the leanest). Local build and configuration details are in `docker/unified/README.md`.

## Selecting the FancyLM revision

Check out the commit or tag you want, then build from that working tree:

```bash
git switch --detach <commit-or-tag>
./docker/unified/build-image.sh --vulkan
```

The build compiles `fancylm`, `vllm-wrapper` and `kubeswap` from the checkout,
including local edits. The image records the checked-out commit in `/versions.txt`.

## Layout: one Dockerfile per piece

| file | produces |
| --- | --- |
| `base-<backend>.Dockerfile` | the builder base (compilers, CUDA/Vulkan SDK) |
| `<project>.Dockerfile` + `install-<project>.sh` | one upstream project, as a `scratch` image of `/install` |
| `runtime.Dockerfile` | the final image, copying those `/install` trees into `/usr/local/bin` |

`runtime.Dockerfile` is the assembly point: each project gets a `FROM
${PROJECT_IMAGE}` stage, and the runtime section `COPY`s the binaries out.
The `unified-binaries` target in `docker/fancylm.Containerfile` provides the three Go binaries.

### Adding an engine

1. Write `<project>.Dockerfile` (compiles the upstream into a `scratch`
   image with `/install/bin/<server>`).
2. Write `install-<project>.sh` (clone/pin/build — the two files are the
   project's complete build inputs; look at `whisper` for the smallest
   example).
3. In `runtime.Dockerfile`: add the `FROM ${PROJECT_IMAGE} AS
   project-src` stage and `COPY --from=project-src /install/bin/<server>
   /usr/local/bin/` lines.
4. Register the stage in `build-image.sh`.

In a model's `cmd`, the new binary is then selected with
`--command <server>` — no other kubeswap concept changes.

## Verifying the image

The image entrypoint runs FancyLM (the head-end), so override it to test
the tools:

```bash
docker run --rm --entrypoint kubeswap <image> version
docker run --rm --entrypoint llama-server <image> --version
docker run --rm --entrypoint sd-server <image> --version
docker run --rm --entrypoint whisper-server <image> --version
```

Compare the revision from `kubeswap version` with `git rev-parse HEAD` in the checkout.
