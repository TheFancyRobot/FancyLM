#!/bin/bash
#
# Build script for the unified container.
#
# Usage:
#   ./build-image.sh --cuda                              # Build CUDA 12 image
#   ./build-image.sh --cuda13                            # Build CUDA 13 image
#   ./build-image.sh --vulkan                            # Build Vulkan image
#   ./build-image.sh --cuda13 --platform=linux/arm64     # Build for another arch
#   ./build-image.sh --cuda --no-cache                   # Build without cache
#   LLAMA_REF=b1234 ./build-image.sh --vulkan            # Pin llama.cpp to a commit hash
#   LLAMA_REF=v1.2.3 ./build-image.sh --cuda             # Pin llama.cpp to a tag
#   WHISPER_REF=v1.0.0 ./build-image.sh --vulkan         # Pin whisper.cpp to a tag
#   SD_REF=master ./build-image.sh --cuda                # Pin stable-diffusion.cpp to a branch
#   AUDIO_REF=main ./build-image.sh --cuda               # Pin audio.cpp to a branch
#   IK_LLAMA_REF=main ./build-image.sh --cuda            # Pin ik_llama.cpp to main branch
#
# The build is one Dockerfile per piece:
#
#   base-<backend>.Dockerfile  the local builder base
#   <project>.Dockerfile       one upstream project -> a scratch image of /install
#   runtime.Dockerfile         copies those /install trees into the final image
#
# artifact_tag hashes the compile inputs independently of the runtime image.
#
# CUDA variants. --cuda and --cuda13 are the same CUDA build against different
# toolkits: CUDA 12 compiled for Pascal through Ada, and CUDA 13 compiled for
# Turing through Blackwell. CUDA 13 dropped Maxwell, Pascal and Volta from nvcc
# entirely, so one image cannot cover both ranges. Only CUDA_VERSION and
# CMAKE_CUDA_ARCHITECTURES differ between them, and the builder base's tag is
# already keyed on both, so the two variants get their own base and artifacts
# images without any Dockerfile or install script knowing about the split.
#
set -euo pipefail

# BACKEND picks the build itself (which base Dockerfile, which cmake flags).
# VARIANT names the local build variant, and is what every image tag is
# built from: cuda and cuda13 are both BACKEND=cuda.
BACKEND=""
VARIANT=""
NO_CACHE=false
MODE="unified"
WHISPER_FFMPEG="${WHISPER_FFMPEG:-yes}"

PLATFORM="${PLATFORM:-}"
ARTIFACT_REPO="${ARTIFACT_REPO:-fancylm-build}"

# Upstream projects compiled into the image.
ALL_PROJECTS=(whisper sd audio llama ik-llama)

# --consumer narrows ik_llama.cpp's CUDA architectures; see IK_CUDA_ARCHITECTURES.
CONSUMER=false

for arg in "$@"; do
    case $arg in
        --cuda)    BACKEND="cuda";   VARIANT="cuda" ;;
        --cuda13)  BACKEND="cuda";   VARIANT="cuda13" ;;
        --vulkan)  BACKEND="vulkan"; VARIANT="vulkan" ;;
        --no-cache) NO_CACHE=true ;;
        --consumer) CONSUMER=true ;;
        --resolve)  MODE="resolve" ;;
        --platform=*)  PLATFORM="${arg#*=}" ;;
        --push|--manifest|--stage=*|--assemble|--platforms=*)
            echo "Bundled engine publication is disabled. Build locally with --cuda, --cuda13 or --vulkan." >&2
            exit 2 ;;
        --help|-h)
            echo "Usage: ./build-image.sh --cuda|--cuda13|--vulkan [--no-cache]"
            echo ""
            echo "Options:"
            echo "  --cuda      Build CUDA 12 image, Pascal through Ada (sm 60-89)"
            echo "  --cuda13    Build CUDA 13 image, Turing through Blackwell (sm 75-120)"
            echo "  --vulkan    Build Vulkan image (AMD GPUs and compatible hardware)"
            echo "  --no-cache  Force rebuild without using Docker cache"
            echo "  --platform=PLATFORM  linux/amd64 or linux/arm64 (default: this host)"
            echo "  --consumer  Compile ik_llama.cpp for consumer GPUs only on --cuda13 amd64"
            echo "              (75-virtual;86-real;89-real;120-real)"
            echo "  --help, -h  Show this help message"
            echo ""
            echo "  --resolve   Print upstream revisions without building"
            echo "Environment variables:"
            echo "  DOCKER_IMAGE_TAG     Set custom image tag (default: fancylm:unified-<variant>,"
            echo "                       e.g. fancylm:unified-cuda13)"
            echo "  LLAMA_REF            Pin llama.cpp to a commit, tag, or branch"
            echo "  WHISPER_REF          Pin whisper.cpp to a commit, tag, or branch"
            echo "  SD_REF               Pin stable-diffusion.cpp to a commit, tag, or branch"
            echo "  AUDIO_REF            Pin audio.cpp to a commit, tag, or branch"
            echo "  IK_LLAMA_REF         Pin ik_llama.cpp to a commit, tag, or branch"
            echo "  WHISPER_FFMPEG       Enable whisper.cpp FFmpeg support (default: yes)"
            echo "  CMAKE_CUDA_ARCHITECTURES  CUDA compute capabilities to compile natively"
            echo "                       (default: 60;61;70;75;86;89 for --cuda,"
            echo "                       75;80;86;89;90;100;120 for --cuda13 on amd64,"
            echo "                       121 for --cuda13 on arm64)"
            echo "  IK_CUDA_ARCHITECTURES  CUDA architectures for ik_llama.cpp only; overrides"
            echo "                       --consumer. Empty uses CMAKE_CUDA_ARCHITECTURES"
            echo "                       (default: empty)"
            echo "  CUDA_VERSION         CUDA toolkit/runtime version as an nvidia/cuda image tag"
            echo "                       (default: 12.9.1 for --cuda, 13.3.1 for --cuda13)"
            exit 0
            ;;
        *) echo "Unknown argument: $arg" >&2; exit 2 ;;
    esac
done

if [[ -z "$BACKEND" ]]; then
    echo "Error: No backend specified. Please use --cuda, --cuda13 or --vulkan."
    echo ""
    echo "Usage: ./build-image.sh --cuda|--cuda13|--vulkan [--no-cache]"
    exit 1
fi

# The architecture being built for. Every stage compiles natively on a machine
# of this architecture. By default the local build uses the host.
if [[ -n "${PLATFORM}" ]]; then
    case "${PLATFORM}" in
        linux/amd64) ARCH="amd64" ;;
        linux/arm64) ARCH="arm64" ;;
        *) echo "ERROR: unsupported platform '${PLATFORM}' (use linux/amd64 or linux/arm64)" >&2; exit 1 ;;
    esac
else
    case "$(uname -m)" in
        x86_64)        ARCH="amd64" ;;
        aarch64|arm64) ARCH="arm64" ;;
        *) echo "ERROR: unsupported host architecture '$(uname -m)'" >&2; exit 1 ;;
    esac
fi

# Architecture qualifier for the base and artifacts tags below. amd64 keeps the
# unsuffixed names it has always had, so introducing a second architecture
# invalidates nothing: every artifacts image published to date stays addressable
# and no amd64 project recompiles. Anything else is suffixed.
if [[ "${ARCH}" == "amd64" ]]; then
    ARCH_TAG=""
else
    ARCH_TAG="-${ARCH}"
fi

# CUDA toolkit/runtime version, matching nvidia/cuda image tags, and the compute
# capabilities compiled as SASS. Together they are what separates the two CUDA
# variants: the builder base and the runtime image are both built from
# CUDA_VERSION, so compiled binaries and their runtime libraries always come
# from the same CUDA, and the base tag is keyed on both.
#
#   cuda    CUDA 12: Pascal (60/61) through Ada (89). 12.x still ships nvcc
#           support for Maxwell, Pascal and Volta.
#   cuda13  CUDA 13: Turing (75) through Blackwell, by way of Ampere (80/86),
#           Ada (89) and Hopper (90). CUDA 13 removed everything below Turing
#           from nvcc, and FancyLM still ships images for those cards, hence
#           two CUDA variants rather than a version bump.
#
# The architecture lists differ by platform because the hardware does. On amd64
# the range is Turing through Blackwell on PCIe cards. On arm64 the only NVIDIA
# parts that exist are Grace pairings, and the arm64 image exists for one of
# them: GB10, the Blackwell GPU in DGX Spark, at 121. Nothing else is compiled,
# to keep the build short. GH200 (90), GB200 (100) and a discrete RTX 50xx or
# RTX PRO card in an aarch64 host (120) cannot run this image: 12.x targets are
# real-only (see below) and 9.0/10.x have no PTX in it to JIT from.
#
# Two things about Blackwell shape these lists. It spans two CUDA major versions
# -- datacenter parts are compute 10.x (100, 103), GeForce, RTX PRO and GB10 are
# 12.x (120, 121) -- and PTX only JITs forward within a major version, so the two
# branches cannot stand in for each other and both have to be listed. And ggml
# rewrites any plain 12X into the architecture-specific 12Xa, because Blackwell's
# FP4 tensor core instructions exist only under that target. Writing 120 is
# therefore what gets RTX 50xx and RTX PRO Blackwell native FP4 code, and writing
# 120a here would only risk ik_llama.cpp, the one project with no such rewrite.
# The 12Xa targets are real-only though: nothing in the 12.x family is reachable
# by JIT, so a 12.x part runs only if it is named here.
#
# Jetson's 87 and Thor's 110 are left out: those boards need an l4t base image,
# not nvidia/cuda. Only the CUDA base reads these as build args; the projects
# inherit the architectures through the base image's ENV.
case "${VARIANT}:${ARCH}" in
    cuda13:arm64)
        CUDA_VERSION="${CUDA_VERSION:-13.3.1}"
        CMAKE_CUDA_ARCHITECTURES="${CMAKE_CUDA_ARCHITECTURES:-121}"
        ;;
    cuda13:*)
        CUDA_VERSION="${CUDA_VERSION:-13.3.1}"
        CMAKE_CUDA_ARCHITECTURES="${CMAKE_CUDA_ARCHITECTURES:-75;80;86;89;90;100;120}"
        ;;
    *)
        CUDA_VERSION="${CUDA_VERSION:-12.9.1}"
        CMAKE_CUDA_ARCHITECTURES="${CMAKE_CUDA_ARCHITECTURES:-60;61;70;75;86;89}"
        ;;
esac

# ik_llama.cpp compiles far more CUDA template instances than the other
# projects, and a change to a shared ggml header (most days, upstream) misses
# every one of them in ccache. Compiled for the full cuda13 amd64 list that
# overran the CI job's time limit, so on that image ik_llama.cpp targets
# consumer cards only: SASS for Ampere (RTX 30xx), Ada (RTX 40xx) and
# Blackwell (RTX 50xx, RTX PRO), plus Turing PTX that RTX 20xx / GTX 16xx JIT
# on first load. Datacenter parts (A100, H100, B200) are not supported by
# ik-llama-server in that image: ik picks kernels from the GPU's compute
# capability, so running lower PTX can launch a kernel that was never compiled
# and abort (issue #1185).
#
# --consumer turns that list on. An explicit
# IK_CUDA_ARCHITECTURES wins either way; empty means use CMAKE_CUDA_ARCHITECTURES.
IK_CUDA_ARCHITECTURES="${IK_CUDA_ARCHITECTURES:-}"
if [[ "${CONSUMER}" == true && -z "${IK_CUDA_ARCHITECTURES}" \
      && "${VARIANT}:${ARCH}" == "cuda13:amd64" ]]; then
    IK_CUDA_ARCHITECTURES="75-virtual;86-real;89-real;120-real"
fi

# The value becomes part of nvidia/cuda image tags, so a bad version should
# fail here with a clear message rather than a docker "image not found".
if [[ "$BACKEND" == "cuda" && ! "$CUDA_VERSION" =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]]; then
    echo "ERROR: CUDA_VERSION '${CUDA_VERSION}' is not a valid nvidia/cuda version (e.g., 12.9.1)" >&2
    exit 1
fi

# --resolve emits machine-readable output only, so the progress chatter that
# every other mode prints has to stay off it.
log() {
    if [[ "$MODE" != "resolve" ]]; then
        echo "$@"
    fi
}

DOCKER_IMAGE_TAG="${DOCKER_IMAGE_TAG:-fancylm:unified-${VARIANT}}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Git repository URLs
LLAMA_REPO="https://github.com/ggml-org/llama.cpp.git"
LLAMA_DEFAULT_REF="master"
WHISPER_REPO="https://github.com/ggml-org/whisper.cpp.git"
SD_REPO="https://github.com/leejet/stable-diffusion.cpp.git"
AUDIO_REPO="https://github.com/0xShug0/audio.cpp.git"
IK_LLAMA_REPO="https://github.com/ikawrakow/ik_llama.cpp.git"

# Resolve a git ref (commit hash, tag, or branch) to a full commit hash.
# Requires only: git, network access to the remote.
resolve_ref() {
    local repo_url="$1"
    local ref="$2"

    # Full 40-char SHA — use as-is
    if [[ "${ref}" =~ ^[0-9a-f]{40}$ ]]; then
        echo "${ref}"
        return
    fi

    # Try tag then branch (exact match)
    local hash
    hash=$(git ls-remote "${repo_url}" "refs/tags/${ref}" "refs/heads/${ref}" 2>/dev/null | head -1 | cut -f1)
    if [[ -n "${hash}" ]]; then
        echo "${hash}"
        return
    fi

    # Short hash (7+ chars): scan all refs for a SHA with this prefix
    if [[ "${ref}" =~ ^[0-9a-f]{7,}$ ]]; then
        hash=$(git ls-remote "${repo_url}" 2>/dev/null | grep "^${ref}" | head -1 | cut -f1)
        if [[ -n "${hash}" ]]; then
            echo "${hash}"
            return
        fi
    fi

    echo "ERROR: Could not resolve ref '${ref}' for ${repo_url}" >&2
    if [[ "${ref}" =~ ^[0-9a-f]+$ && ${#ref} -lt 7 ]]; then
        echo "  Short hashes must be at least 7 characters (got ${#ref})." >&2
    else
        echo "  Tried: tag, branch, git ls-remote prefix match" >&2
    fi
    echo "  Use a full 40-char SHA, a tag name, a branch name, or a 7+ char short hash." >&2
    return 1
}

# Resolve HEAD of a repo without needing to know the default branch name.
get_latest_hash() {
    git ls-remote "${1}" HEAD 2>/dev/null | head -1 | cut -f1
}

# Projects built for this backend. Every project currently builds on every
# backend; this stays a function rather than a plain reference to
# ALL_PROJECTS so a future backend-specific project has one place to skip.
backend_projects() {
    local project
    for project in "${ALL_PROJECTS[@]}"; do
        echo "${project}"
    done
}

project_hash() {
    case "$1" in
        whisper)  echo "${WHISPER_HASH}" ;;
        sd)       echo "${SD_HASH}" ;;
        audio)    echo "${AUDIO_HASH}" ;;
        llama)    echo "${LLAMA_HASH}" ;;
        ik-llama) echo "${IK_LLAMA_HASH}" ;;
        *) echo "ERROR: unknown project '$1'" >&2; return 1 ;;
    esac
}

project_image_arg() {
    case "$1" in
        whisper)  echo "WHISPER_IMAGE" ;;
        sd)       echo "SD_IMAGE" ;;
        audio)    echo "AUDIO_IMAGE" ;;
        llama)    echo "LLAMA_IMAGE" ;;
        ik-llama) echo "IK_LLAMA_IMAGE" ;;
        *) echo "ERROR: unknown project '$1'" >&2; return 1 ;;
    esac
}

# The builder base is addressed by its own Dockerfile's content, so the
# backends move independently and a base edit propagates into every project
# tag below without anything having to inspect the base.
base_tag() {
    local h
    # The CUDA base bakes CMAKE_CUDA_ARCHITECTURES into its ENV and the
    # CUDA_VERSION into its FROM line, so an override of either must change
    # the tag even though the Dockerfile is unchanged. That is also what keeps
    # the cuda and cuda13 variants apart: they share base-cuda.Dockerfile and
    # differ only in these two values.
    h="$( {
        cat "${SCRIPT_DIR}/base-${BACKEND}.Dockerfile"
        if [[ "${BACKEND}" == "cuda" ]]; then
            echo "${CMAKE_CUDA_ARCHITECTURES}"
            echo "${CUDA_VERSION}"
        fi
    } | sha256sum | cut -c1-12)"
    echo "${ARTIFACT_REPO}:base-${VARIANT}${ARCH_TAG}-${h}"
}

# A project's artifacts are determined by the upstream commit plus its recipe:
# its own Dockerfile, its install script, the base it compiles from, and the
# build args it reads. All of them are files or tags -- nothing is inferred.
artifact_tag() {
    local project="$1" commit recipe
    commit="$(project_hash "${project}")" || return 1
    recipe="$( {
        cat "${SCRIPT_DIR}/${project}.Dockerfile"
        cat "${SCRIPT_DIR}/install-${project}.sh"
        cat "${SCRIPT_DIR}/ccache-build.sh"
        if [[ "$project" == llama ]]; then
            cat "${SCRIPT_DIR}/llama-load-progress.patch"
        fi
        echo "base=$(base_tag)"
        echo "WHISPER_FFMPEG=${WHISPER_FFMPEG}"
        # Only ik_llama.cpp reads it, so only its tag moves when it changes.
        if [[ "${project}" == "ik-llama" ]]; then
            echo "IK_CUDA_ARCHITECTURES=${IK_CUDA_ARCHITECTURES}"
        fi
    } | sha256sum | cut -c1-8 )"
    echo "${ARTIFACT_REPO}:art-${project}-${VARIANT}${ARCH_TAG}-${commit:0:12}-${recipe}"
}

log "FancyLM local unified build (${VARIANT}, ${ARCH})"

if [[ -n "${LLAMA_REF:-}" ]]; then
    LLAMA_HASH=$(resolve_ref "${LLAMA_REPO}" "${LLAMA_REF}") || exit 1
    log "llama.cpp: ${LLAMA_REF} -> ${LLAMA_HASH}"
else
    LLAMA_HASH=$(resolve_ref "${LLAMA_REPO}" "${LLAMA_DEFAULT_REF}") || exit 1
    [[ -n "${LLAMA_HASH}" ]] || { echo "ERROR: Could not determine latest commit for llama.cpp (${LLAMA_DEFAULT_REF})" >&2; exit 1; }
    log "llama.cpp: ${LLAMA_DEFAULT_REF} (default): ${LLAMA_HASH}"
fi

if [[ -n "${WHISPER_REF:-}" ]]; then
    WHISPER_HASH=$(resolve_ref "${WHISPER_REPO}" "${WHISPER_REF}") || exit 1
    log "whisper.cpp: ${WHISPER_REF} -> ${WHISPER_HASH}"
else
    WHISPER_HASH=$(get_latest_hash "${WHISPER_REPO}")
    [[ -n "${WHISPER_HASH}" ]] || { echo "ERROR: Could not determine latest commit for whisper.cpp" >&2; exit 1; }
    log "whisper.cpp: latest HEAD: ${WHISPER_HASH}"
fi

if [[ -n "${SD_REF:-}" ]]; then
    SD_HASH=$(resolve_ref "${SD_REPO}" "${SD_REF}") || exit 1
    log "stable-diffusion.cpp: ${SD_REF} -> ${SD_HASH}"
else
    SD_HASH=$(get_latest_hash "${SD_REPO}")
    [[ -n "${SD_HASH}" ]] || { echo "ERROR: Could not determine latest commit for stable-diffusion.cpp" >&2; exit 1; }
    log "stable-diffusion.cpp: latest HEAD: ${SD_HASH}"
fi

if [[ -n "${AUDIO_REF:-}" ]]; then
    AUDIO_HASH=$(resolve_ref "${AUDIO_REPO}" "${AUDIO_REF}") || exit 1
    log "audio.cpp: ${AUDIO_REF} -> ${AUDIO_HASH}"
else
    AUDIO_HASH=$(get_latest_hash "${AUDIO_REPO}")
    [[ -n "${AUDIO_HASH}" ]] || { echo "ERROR: Could not determine latest commit for audio.cpp" >&2; exit 1; }
    log "audio.cpp: latest HEAD: ${AUDIO_HASH}"
fi

if [[ -n "${IK_LLAMA_REF:-}" ]]; then
    IK_LLAMA_HASH=$(resolve_ref "${IK_LLAMA_REPO}" "${IK_LLAMA_REF}") || exit 1
    log "ik_llama.cpp: ${IK_LLAMA_REF} -> ${IK_LLAMA_HASH}"
else
    IK_LLAMA_HASH=$(get_latest_hash "${IK_LLAMA_REPO}")
    [[ -n "${IK_LLAMA_HASH}" ]] || { echo "ERROR: Could not determine latest commit for ik_llama.cpp" >&2; exit 1; }
    log "ik_llama.cpp: latest HEAD: ${IK_LLAMA_HASH}"
fi

if [[ "$MODE" == "resolve" ]]; then
    echo "llama_hash=${LLAMA_HASH}"
    echo "whisper_hash=${WHISPER_HASH}"
    echo "sd_hash=${SD_HASH}"
    echo "audio_hash=${AUDIO_HASH}"
    echo "ik_llama_hash=${IK_LLAMA_HASH}"
    exit 0
fi

CACHE_ARGS=()
if [[ "$NO_CACHE" == true ]]; then
    CACHE_ARGS+=(--no-cache)
    echo "Note: Building without cache"
fi

BASE_TAG="$(base_tag)"

PLATFORM_ARGS=()
if [[ -n "${PLATFORM}" ]]; then
    PLATFORM_ARGS+=(--platform="${PLATFORM}")
fi

RUNTIME_TAG="${DOCKER_IMAGE_TAG}"
ROOTLESS_TAG="${RUNTIME_TAG}-rootless"

# ── Builders ──────────────────────────────────────────────────────────

build_base() {
    local args=()
    if [[ "${BACKEND}" == "cuda" ]]; then
        args+=(--build-arg "CMAKE_CUDA_ARCHITECTURES=${CMAKE_CUDA_ARCHITECTURES}")
        args+=(--build-arg "CUDA_VERSION=${CUDA_VERSION}")
    fi
    echo ""
    echo "=========================================="
    echo "Building builder base (${VARIANT})..."
    echo "=========================================="
    echo ""
    DOCKER_BUILDKIT=1 docker buildx build --builder default --load \
        -f "${SCRIPT_DIR}/base-${BACKEND}.Dockerfile" \
        -t "${BASE_TAG}" \
        "${args[@]}" \
        "${PLATFORM_ARGS[@]}" \
        "${CACHE_ARGS[@]}" \
        "${SCRIPT_DIR}"
}

build_project() {
    local project="$1" tag="$2"
    echo ""
    echo "=========================================="
    echo "Building ${project} artifacts (${VARIANT})..."
    echo "=========================================="
    echo ""
    DOCKER_BUILDKIT=1 docker buildx build --builder default --load \
        -f "${SCRIPT_DIR}/${project}.Dockerfile" \
        -t "${tag}" \
        --build-arg "BUILDER_BASE=${BASE_TAG}" \
        --build-arg "CCACHE_SEED=${BASE_TAG}" \
        --build-arg "BACKEND=${BACKEND}" \
        --build-arg "WHISPER_FFMPEG=${WHISPER_FFMPEG}" \
        --build-arg "WHISPER_COMMIT_HASH=${WHISPER_HASH}" \
        --build-arg "SD_COMMIT_HASH=${SD_HASH}" \
        --build-arg "AUDIO_COMMIT_HASH=${AUDIO_HASH}" \
        --build-arg "LLAMA_COMMIT_HASH=${LLAMA_HASH}" \
        --build-arg "IK_LLAMA_COMMIT_HASH=${IK_LLAMA_HASH}" \
        --build-arg "IK_CUDA_ARCHITECTURES=${IK_CUDA_ARCHITECTURES}" \
        "${PLATFORM_ARGS[@]}" \
        "${CACHE_ARGS[@]}" \
        "${SCRIPT_DIR}"
}

build_runtime() (
    # Export the Go binaries and notices as a named BuildKit context. Both the
    # docker and docker-container drivers can use it without a registry.
    local binaries revision version
    binaries=$(mktemp -d)
    trap 'rm -rf "$binaries"' EXIT
    revision=$(git -C "$SCRIPT_DIR" rev-parse HEAD)
    version=$(git -C "$SCRIPT_DIR" describe --tags --match 'v[0-9]*' --always --dirty)
    docker buildx build --target unified-binaries --output "type=local,dest=$binaries" \
        -f "$SCRIPT_DIR/../fancylm.Containerfile" \
        --build-arg "FANCYLM_REVISION=$revision" \
        --build-arg "FANCYLM_VERSION=$version" \
        "${PLATFORM_ARGS[@]}" "${CACHE_ARGS[@]}" "$SCRIPT_DIR/../.."

    local args=(
        --build-arg "BACKEND=${BACKEND}"
        --build-arg "BUILDER_BASE=${BASE_TAG}"
        --build-context "fancylm-binaries=$binaries"
        --build-arg "FANCYLM_VERSION=$version"
        --build-arg "FANCYLM_BUILD_DATE=$(git -C "$SCRIPT_DIR" show -s --format=%cI HEAD)"
        --build-arg "FANCYLM_REVISION=$revision"
        --build-arg "LLAMA_COMMIT_HASH=${LLAMA_HASH}"
        --build-arg "WHISPER_COMMIT_HASH=${WHISPER_HASH}"
        --build-arg "SD_COMMIT_HASH=${SD_HASH}"
        --build-arg "AUDIO_COMMIT_HASH=${AUDIO_HASH}"
        --build-arg "IK_LLAMA_COMMIT_HASH=${IK_LLAMA_HASH}"
        --build-arg "CUDA_VERSION=${CUDA_VERSION}"
        --build-arg "CMAKE_CUDA_ARCHITECTURES=${CMAKE_CUDA_ARCHITECTURES}"
        --build-arg "IK_CUDA_ARCHITECTURES=${IK_CUDA_ARCHITECTURES}"
        --build-arg "VARIANT=${VARIANT}"
    )
    local project
    while read -r project; do
        args+=(--build-arg "$(project_image_arg "${project}")=$(artifact_tag "${project}")")
    done < <(backend_projects)

    echo ""
    echo "=========================================="
    echo "Building runtime image (${VARIANT})..."
    echo "=========================================="
    echo ""
    DOCKER_BUILDKIT=1 docker buildx build --builder default --load \
        -f "${SCRIPT_DIR}/runtime.Dockerfile" \
        -t "${RUNTIME_TAG}" \
        "${args[@]}" "${PLATFORM_ARGS[@]}" "${CACHE_ARGS[@]}" \
        "${SCRIPT_DIR}"
)

# The rootless image is the finished runtime image plus a non-root user.
#
# It builds with the `default` builder -- the docker daemon -- on purpose. Its
# FROM names the image the step above just loaded, and only the daemon has that
# image: a docker-container builder resolves FROM through the registry, where it
# found the *previously published* runtime image and silently layered the user
# onto a build one night old.
build_rootless() {
    echo ""
    echo "=========================================="
    echo "Building rootless image (${VARIANT}, ${ARCH})..."
    echo "=========================================="
    echo ""
    DOCKER_BUILDKIT=1 docker buildx build --builder default --load \
        -f "${SCRIPT_DIR}/rootless.Dockerfile" \
        -t "${ROOTLESS_TAG}" \
        --build-arg "BASE_IMAGE=${RUNTIME_TAG}" \
        "${PLATFORM_ARGS[@]}" \
        "${SCRIPT_DIR}"
}

build_base
while read -r project; do
    build_project "${project}" "$(artifact_tag "${project}")"
done < <(backend_projects)

build_runtime

echo ""
echo "=========================================="
echo "Verifying build artifacts..."
echo "=========================================="
echo ""

EXPECTED_BINARIES=(llama-server llama-cli llama-bench whisper-server whisper-cli sd-server sd-cli audiocpp_server audiocpp_cli fancylm kubeswap vllm-wrapper ik-llama-server)

MISSING_BINARIES=()
for binary in "${EXPECTED_BINARIES[@]}"; do
    if ! docker run --rm --entrypoint which "${RUNTIME_TAG}" "${binary}" >/dev/null 2>&1; then
        MISSING_BINARIES+=("${binary}")
    fi
done

if [[ ${#MISSING_BINARIES[@]} -gt 0 ]]; then
    echo "ERROR: Build succeeded but the following binaries are missing:"
    for binary in "${MISSING_BINARIES[@]}"; do
        echo "  - ${binary}"
    done
    echo ""
    echo "Try running with --no-cache flag:"
    echo "  ./build-image.sh --${VARIANT} --no-cache"
    exit 1
fi

echo "All expected binaries verified: ${EXPECTED_BINARIES[*]}"

# audio.cpp must be a deployment build: the model_specs catalog is compiled into
# the binaries, since the image ships no model_specs/ directory for the runtime
# to discover. Without it every load of a package without an embedded spec fails
# with "model spec not found for family ...". The compiled catalog is raw JSON in
# .rodata, so grepping the binary for a known spec confirms it is there.
if ! docker run --rm --entrypoint grep "${RUNTIME_TAG}" \
        -aq '"family": "pocket_tts"' /usr/local/bin/audiocpp_server; then
    echo "ERROR: audiocpp_server was not built with AUDIOCPP_DEPLOYMENT_BUILD=ON;"
    echo "       its compiled model spec catalog is missing."
    exit 1
fi

# Run the binary so a missing runtime library is caught here rather than on a
# user's first request. CUDA builds link libcuda.so.1, which the NVIDIA
# container runtime only injects with --gpus; point at the stub copied into the
# image so this works on a build machine with no GPU.
SMOKE_ARGS=(--rm)
if [[ "$BACKEND" == "cuda" ]]; then
    SMOKE_ARGS+=(-e "LD_LIBRARY_PATH=/usr/local/cuda/lib64/stubs:/usr/local/cuda/lib64")
fi

if ! docker run "${SMOKE_ARGS[@]}" --entrypoint audiocpp_server "${RUNTIME_TAG}" --help >/dev/null; then
    echo "ERROR: audiocpp_server --help failed; the binary or its runtime"
    echo "       libraries are broken in the image."
    exit 1
fi

# Kokoro, SanoTTS and Inflect phonemize with the eSpeak-ng linked into
# audio.cpp. It reads its data from espeak-ng-data next to the executable; a
# packed espeak-ng-data.bin there would be used instead and unpacked into
# $HOME/.cache, which is not writable in every image.
if ! docker run --rm --entrypoint sh "${RUNTIME_TAG}" -c \
        'test -f /usr/local/bin/espeak-ng-data/phontab &&
         test -f /usr/local/bin/espeak-ng-data/en_dict &&
         test ! -e /usr/local/bin/espeak-ng-data.bin &&
         test -f /usr/local/share/audiocpp/licenses/espeak-ng/COPYING'; then
    echo "ERROR: eSpeak-ng data or license files are missing from the image;"
    echo "       Kokoro and other eSpeak-based audio.cpp models will fail."
    exit 1
fi

echo "audio.cpp verified: deployment build (compiled model spec catalog), eSpeak-ng data, binary runs"

# The entrypoint turns FANCYLM_* variables into flags. Point -config at a path
# that cannot exist and look for it in FancyLM's own output: nothing but
# run.sh can have put it on the command line. run.sh echoes the command line
# too, so its line is filtered out first -- otherwise this would pass on our own
# echo without the binary ever having received the flag.
#
# The container exits non-zero here by design, so the output is captured rather
# than piped: under `set -o pipefail` a pipeline would report the expected
# failure as a failed check.
ENTRYPOINT_PROBE="/nonexistent/fancylm-env-probe.yaml"
PROBE_OUT="$(docker run --rm -e "FANCYLM_CONFIG=${ENTRYPOINT_PROBE}" "${RUNTIME_TAG}" 2>&1 || true)"
if ! grep -v '^run\.sh:' <<<"${PROBE_OUT}" | grep -qF -- "${ENTRYPOINT_PROBE}"; then
    echo "ERROR: FANCYLM_CONFIG did not reach fancylm as -config;"
    echo "       run.sh is not translating environment variables into flags."
    echo "Container output:"
    echo "${PROBE_OUT}"
    exit 1
fi

# The starter config the image ships has to load, or a container started with
# nothing mounted exits on its first run. -validate only loads the config -- no
# listener, no hardware detection -- so this is cheap and catches the config
# drifting into something unloadable. This calls FancyLM directly with
# arguments (bypassing run.sh's env-var mapping, which does not cover
# -validate -- see run.sh for why) at the same path run.sh defaults -config to.
VALIDATE_OUT="$(docker run --rm "${RUNTIME_TAG}" -config /etc/fancylm/config/config.yaml -validate 2>&1 || true)"
if ! grep -q "config is valid" <<<"${VALIDATE_OUT}"; then
    echo "ERROR: the config shipped at /etc/fancylm/config/config.yaml does not load,"
    echo "       so this image exits immediately when run with nothing mounted."
    echo "Container output:"
    echo "${VALIDATE_OUT}"
    exit 1
fi

# A value that is not a boolean has to stop the container rather than be read as
# "off", which would leave the server running with a setting the operator
# believes they turned on.
if docker run --rm -e FANCYLM_WATCH_CONFIG=notabool "${RUNTIME_TAG}" >/dev/null 2>&1; then
    echo "ERROR: FANCYLM_WATCH_CONFIG=notabool was accepted; run.sh should"
    echo "       refuse a non-boolean instead of treating it as false."
    exit 1
fi

echo "entrypoint verified: FANCYLM_* variables become flags"

build_rootless

echo "Rootless image built: ${ROOTLESS_TAG}"

echo ""
echo "=========================================="
echo "Build complete!"
echo "=========================================="
echo ""
echo "Image tags:"
echo "  ${RUNTIME_TAG}"
echo "  ${ROOTLESS_TAG}"
echo ""
echo "Built with:"
echo "  platform:             linux/${ARCH}"
echo "  llama.cpp:            ${LLAMA_HASH}"
echo "  whisper.cpp:          ${WHISPER_HASH}"
echo "  stable-diffusion.cpp: ${SD_HASH}"
echo "  audio.cpp:            ${AUDIO_HASH}"
echo "  ik_llama.cpp:         ${IK_LLAMA_HASH}"
if [[ "$BACKEND" == "cuda" ]]; then
    echo "  CUDA version:         ${CUDA_VERSION}"
    echo "  CUDA architectures:   ${CMAKE_CUDA_ARCHITECTURES}"
    if [[ -n "${IK_CUDA_ARCHITECTURES}" ]]; then
        echo "  ik_llama.cpp CUDA:    ${IK_CUDA_ARCHITECTURES}"
    fi
fi
echo "  fancylm:           $(docker run --rm --entrypoint cat "${RUNTIME_TAG}" /versions.txt | grep fancylm | cut -d' ' -f2-)"
echo ""
if [[ "$BACKEND" == "vulkan" ]]; then
    echo "Run with:"
    echo "  docker run -it --rm --device /dev/dri:/dev/dri ${RUNTIME_TAG}"
    echo ""
    echo "Note: For AMD GPUs, you may also need:"
    echo "  docker run -it --rm --device /dev/dri:/dev/dri --group-add video ${RUNTIME_TAG}"
else
    echo "Run with:"
    echo "  docker run -it --rm --gpus all ${RUNTIME_TAG}"
fi
