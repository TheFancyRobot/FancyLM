# Local multi-engine container

Publishing of bundled engine images and build caches is disabled. The default FancyLM container is engine-free.

These optional scripts create a custom FancyLM container that contains:

- llama-server for LLMs, rerank and embedding model support
- sd-server (stable-diffusion.cpp) for image generation
- whisper.cpp for ASR
- audiocpp_server (audio.cpp) for TTS and audio tasks (`/audioapi/v1/tasks/run`)
- vllm-wrapper for vLLM sleep mode support (see [cmd/vllm-wrapper](../../cmd/vllm-wrapper/README.md))
- kubeswap for managing inference backends in a Kubernetes namespace (see [cmd/kubeswap](../../cmd/kubeswap/README.md))

`fancylm`, `vllm-wrapper` and `kubeswap` are built from the checked-out source.
The vLLM wrapper expects a vLLM server started with `--enable-sleep-mode`
that is reachable from the container; vLLM itself is not included in the image.

`kubeswap` is likewise built from the same revision. It is a backend wrapper:
a model's `cmd` runs `kubeswap serve`, which creates/adopts a Deployment +
Service in a namespace and proxies a local port to the backend pod; `cmdStop`
runs `kubeswap delete`. A Kubernetes client (in-cluster token or kubeconfig)
and namespaced RBAC (the Helm chart in `cmd/kubeswap/chart/`
renders a starter ServiceAccount + Role + RoleBinding) are required.

The llama.cpp stage checks out `ggml-org/llama.cpp` and applies the bundled
health-endpoint patch that exposes model loading progress. Its contents are
part of the artifact cache key.

## Local SD variant

For a router with just the Vulkan SD server, build the `with-sd` target
from the repository root on Linux amd64. It builds FancyLM from the same
checkout as the default image and adds `/app/sd-server`. It is local only.

```sh
./docker/build-container.sh --sd
docker run --rm --entrypoint /app/sd-server fancylm:sd --help
```

## Building

```bash
./build-image.sh --cuda      # or --cuda13, or --vulkan
```

Run from `docker/unified/` on the target architecture with the Docker daemon
and Buildx available. The script compiles the engines and loads images in the
local daemon. Select a variant for the host:

| Flag | Local image | Platform |
| --- | --- | --- |
| `--cuda` | `fancylm:unified-cuda` | amd64 |
| `--cuda13` | `fancylm:unified-cuda13` | amd64, arm64 |
| `--vulkan` | `fancylm:unified-vulkan` | amd64 |

Each build also produces a local `-rootless` tag. The builder and project
artifacts stay in the local Docker image store. BuildKit reuses compiler
caches between builds. Set `LLAMA_REF`, `WHISPER_REF`, `SD_REF`,
`AUDIO_REF`, or `IK_LLAMA_REF` to pin engine revisions. Use `--resolve`
to print the selected revisions.

## Configuring with environment variables

The image's entrypoint is `run.sh`, which turns `FANCYLM_*` variables into
FancyLM flags so a compose file or Kubernetes manifest can configure the
server without rewriting its command line. The mapping is mechanical — the flag
name, uppercased, with dashes as underscores:

| variable | flag | default in the image |
|---|---|---|
| `FANCYLM_CONFIG` | `-config` | `/etc/fancylm/config/config.yaml` |
| `FANCYLM_CONFIG_DIR` | `-config-dir` | — |
| `FANCYLM_LISTEN` | `-listen` | `0.0.0.0:8080` |
| `FANCYLM_TLS_CERT_FILE` | `-tls-cert-file` | — |
| `FANCYLM_TLS_KEY_FILE` | `-tls-key-file` | — |
| `FANCYLM_LISTEN_TAILCAT` | `-listen-tailcat` | — |
| `FANCYLM_WATCH_CONFIG` | `-watch-config` | `true` |

```yaml
services:
  fancylm:
    image: fancylm:unified-cuda13
    environment:
      FANCYLM_CONFIG: /models/fancylm.yaml
      FANCYLM_LISTEN: 0.0.0.0:9292
      FANCYLM_WATCH_CONFIG: "false"
```

An unset or empty variable contributes nothing, leaving FancyLM's own
default. Booleans take `true`/`false`, `1`/`0`, `yes`/`no` or `on`/`off` in any
case; anything else stops the container rather than being read as "off". Setting
`FANCYLM_CONFIG_DIR` alone drops the default `-config`, since `-config-dir` is
additive and would otherwise merge the example models this image ships into your
own set.

`-version` and `-validate` are deliberately not mapped. `-version` as a
variable would only make the container print a version and exit, and
`FANCYLM_VERSION` is the name someone is most likely to already be using to
record which release they run. `-validate` checks the config and exits instead
of serving, so as a standing variable on a long-running container it would
either do nothing or turn the container into something that exits right after
start. Use `docker run <image> -version` or `-config /path -validate` instead.

### Backwards compatibility

Passing arguments to the container still replaces every default, exactly as
overriding `CMD` did before this entrypoint existed:

```bash
# unchanged: runs `fancylm -config /models/my.yaml`, nothing else added
docker run fancylm:unified-cuda13 -config /models/my.yaml
```

Arguments therefore win outright over `FANCYLM_*`, rather than being appended
to flags the entrypoint built. `--entrypoint fancylm` still bypasses the
script entirely.

## The config the image ships

`/etc/fancylm/config/config.yaml` inside the image comes from
`config.example.yaml` in this directory. It is deliberately small — one
gemma-4-12B entry — so a container started with nothing mounted comes up and
there is something working to edit. Mount your own over that path, or point
`FANCYLM_CONFIG` somewhere else.

It is **not** `docs/config.example.yaml`. That file documents every available
option and uses strict `${env.X}` macros, which fail the whole config when the
variable is unset, so it cannot be run as-is — it is reference material. The
image build checks that the container's copy loads with `-validate`.

## audio.cpp

`audiocpp_server` needs its own JSON config listing the models it serves. The
image ships a starter with the backend it was built for already set:

```bash
docker run --rm --entrypoint cat fancylm:unified-cuda \
  /etc/fancylm/audiocpp-server.example.json > /path/to/models/audiocpp-server.json
```

Replace the example entries with your models, then point the `audio` entry in
`config.yaml` at it (see `docs/config.example.yaml`). Every model needs a `family`
matching an audio.cpp model spec, and a `path` to the package inside the
container.

The `backend` field must match the image: `cuda` or `vulkan`. `audiocpp_server`
defaults to `cuda` regardless of how it was compiled, so a vulkan image with an
unset backend fails to load models. The `unified-cuda13` image is a CUDA build,
so its field is `cuda` too — the starter it ships already has it set.

audio.cpp is compiled as a **deployment build**
(`AUDIOCPP_DEPLOYMENT_BUILD=ON`), which compiles the `model_specs/*.json`
catalog into the binaries. Without it the runtime can only use a spec embedded
in a GGUF or found in a `model_specs/` directory near the working directory,
neither of which a container of bare binaries has. The catalog is also
installed at `/usr/local/share/audiocpp/model_specs` for `--model-spec-override`
when a spec needs to be edited or pinned:

```yaml
cmd: |
  audiocpp_server
  --config /models/audiocpp-server.json
  --model-spec-override /usr/local/share/audiocpp/model_specs
  --port ${PORT}
```

### eSpeak-ng

Kokoro, SanoTTS and Inflect use eSpeak-ng to turn text into phonemes. audio.cpp
is built with `AUDIOCPP_STATIC_ESPEAK=ON`, so eSpeak-ng 1.52.0 is linked into
`audiocpp_server` and `audiocpp_cli` and no shared library is needed. Its data
is installed unpacked at `/usr/local/bin/espeak-ng-data`, where audio.cpp looks
for it by default, so these models need no eSpeak settings in the config.
Nothing is written to `$HOME` at runtime.

eSpeak-ng is GPL-3.0-or-later. Its license and the source archive it was built
from are in `/usr/local/share/audiocpp/licenses/espeak-ng`.

### CUDA version

The CUDA toolkit the projects compile against and the runtime libraries the
final image ships both come from `nvidia/cuda` images, pinned to the same
version, so compiled binaries and their runtime libraries always come from the
same CUDA. The default depends on the variant: `12.9.1` for `--cuda` and
`13.3.1` for `--cuda13`.

Set the `CUDA_VERSION` environment variable to use another one — it takes the
version portion of the `nvidia/cuda` image tag, so `CUDA_VERSION=12.6.0` builds
from `nvidia/cuda:12.6.0-devel-ubuntu24.04`. It changes the CUDA base's hash, so
a new version rebuilds the base, all five CUDA projects, and the runtime image
for that variant.

### GPU support

Two CUDA images are built, because CUDA 13 removed Maxwell, Pascal and Volta
from `nvcc` altogether and those cards still need an image:

| image | platform | CUDA | `CMAKE_CUDA_ARCHITECTURES` | covers |
|---|---|---|---|---|
| `unified-cuda` | amd64 | 12.9.1 | `60;61;70;75;86;89` | Pascal (P100, GTX 10xx, P40), Volta (V100), Turing, Ampere, Ada |
| `unified-cuda13` | amd64 | 13.3.1 | `75;80;86;89;90;100;120` | Turing (RTX 20xx, GTX 16xx, Quadro T-series), Ampere (A100, RTX 30xx), Ada (RTX 40xx), Hopper (H100), Blackwell (100 on datacenter parts, 120 on GeForce RTX 50xx and RTX PRO) |
| `unified-cuda13` | arm64 | 13.3.1 | `121` | GB10 (DGX Spark) only. GH200, GB200 and discrete cards in an aarch64 host are not supported |

Those are the compute capabilities compiled as SASS. For most entries CMake also
emits PTX, so an architecture above one of them still runs by JIT-compiling that
PTX — it pays that cost on first load and misses arch-specific kernels. On
`unified-cuda` that covers Ampere (80) and Hopper (90).

That fallback does not work for every project. ik_llama.cpp picks its WMMA
flash-attention kernel from the GPU's compute capability, so on a Volta card
running the sm_61 PTX it launches a kernel that was never compiled and aborts
(issue #1185). That is why `70` is compiled natively on `unified-cuda`.

Blackwell is the exception, in two ways that both matter when editing these
lists.

**`120` is not what actually gets compiled.** ggml's CUDA `CMakeLists.txt`
rewrites any plain `12X` into the architecture-specific `12Xa`, because
Blackwell's FP4 tensor core instructions are not forwards compatible and exist
only under that target. Writing `120` is what you want: it is how an RTX 5090 or
RTX PRO 6000 Blackwell (both GB202, sm_120) gets native FP4-capable code, without
naming `120a` yourself — and naming it yourself would risk `ik_llama.cpp`, an
older fork with no such rewrite, which compiles the plain number. The catch is
that `12Xa` targets are real-only: they emit no PTX, so **nothing in the 12.x
family is reachable by JIT**. A 12.x GPU runs only if its number is listed.

**Blackwell spans two CUDA major versions.** Datacenter parts are compute 10.x
(`100`, `103`); GeForce, RTX PRO and GB10 are 12.x (`120`, `121`). PTX only JITs
forward within a major version, so neither branch can stand in for the other —
dropping `100` does not leave GB200 covered by `120`.

`121` is deliberately absent from the amd64 list. GB10 is a Grace SoC with no
PCIe part, so sm_121 cannot appear in an x86 host; it is listed on arm64, where
it is the whole point.

**The optional `--consumer` flag narrows the CUDA 13 amd64 ik_llama.cpp build.** Its CUDA
build is several times larger than the others', and ik changes a ggml header
that every CUDA file includes most weeks, which misses every object in ccache.
Compiled for the full list, that cold build overran the CI job's time limit. So
`build-image.sh --consumer` sets `IK_CUDA_ARCHITECTURES` to
`75-virtual;86-real;89-real;120-real` for that image, and ik_llama.cpp alone
compiles for it. Omitting the flag compiles ik_llama.cpp for the full list. The following table describes a `--consumer` build:

| GPU | ik-llama-server |
|---|---|
| RTX 30xx, RTX A-series, A10/A40 (86), RTX 40xx, L4/L40 (89), RTX 50xx, RTX PRO Blackwell (120) | native code |
| RTX 20xx, GTX 16xx, T4 (75) | JIT-compiled from PTX on first load, which can take minutes. The driver caches the result in `~/.nv/ComputeCache`; mount it as a volume and raise `CUDA_CACHE_MAXSIZE` so a new container does not pay it again |
| A100 (80), H100/H200 (90), B200 (100) | not supported. They would JIT the 7.5 PTX, but ik picks kernels from the GPU's compute capability and can launch one that was never compiled and abort, as on Volta (issue #1185). Use llama.cpp in the same image |

`/versions.txt` records the list as `ik_llama_cuda_architectures`. Set
`IK_CUDA_ARCHITECTURES` when invoking `build-image.sh` to compile ik_llama.cpp
for a list of your own, with or without `--consumer`.
Unlike mainline ggml, ik_llama.cpp does not rewrite `120` to `120a`, so neither
list gives it native Blackwell FP4 code.

Pick `unified-cuda13` for a Turing (compute 7.5) or newer card and
`unified-cuda` for older supported cards. Build on the target host. Use
`/versions.txt` to check the architecture and revisions compiled into the image.

```bash
docker run --rm --entrypoint cat fancylm:unified-cuda13 /versions.txt
```

To compile an architecture natively that a variant does not list — Jetson's `87`
or Thor's `110`, say, both of which want an l4t base image rather than
`nvidia/cuda` — set `CMAKE_CUDA_ARCHITECTURES` when invoking `build-image.sh`; to
change a default, edit the `case` on `VARIANT` and `ARCH` near the top of that
script. The base is what every CUDA project compiles from, so an addition
lengthens all of them — and changes the base's hash, which rebuilds all five
projects of that variant on that platform.

The Vulkan image builds audio.cpp with `ENGINE_ENABLE_VULKAN=ON`. audio.cpp is
tuned for CUDA, and the server prints a notice on startup that a non-CUDA
backend may have lower performance and model coverage.
