#!/usr/bin/env bash
# Build from the checkout. Only the engine-free router supports --push.
set -euo pipefail
cd "$(dirname "$0")/.."

build_args=(--load)
target=engine-free
image=${IMAGE:-ghcr.io/thefancyrobot/fancylm:latest}

platform=${PLATFORM:-$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}')}
if [[ $# == 1 && $1 == --push ]]; then
    build_args=(--push)
    platform=${PLATFORM:-linux/amd64,linux/arm64}
elif [[ $# == 1 && $1 == --sd ]]; then
    target=with-sd
    image=${IMAGE:-fancylm:sd}
    build_args+=(--build-arg "RUNTIME_BASE=${SD_IMAGE:-ghcr.io/leejet/stable-diffusion.cpp}:${SD_TAG:-master-vulkan}")
elif [[ $# != 0 ]]; then
    echo "Usage: build-container.sh [--push|--sd]" >&2
    exit 2
fi

revision=$(git rev-parse HEAD)
version=${FANCYLM_VERSION:-$(./scripts/release-version.sh describe)}
docker buildx build "${build_args[@]}" --platform "$platform" --target "$target" \
    -f docker/fancylm.Containerfile -t "$image" \
    --build-arg "FANCYLM_VERSION=$version" --build-arg "FANCYLM_REVISION=$revision" \
    --build-arg "FANCYLM_BUILD_DATE=$(git show -s --format=%cI HEAD)" .
