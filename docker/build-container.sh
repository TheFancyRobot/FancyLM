#!/usr/bin/env bash
# Build the engine-free router from the checked-out source.
set -euo pipefail
cd "$(dirname "$0")/.."

output=(--load)
platform=${PLATFORM:-$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}')}
if [[ $# == 1 && $1 == --push ]]; then
    output=(--push)
    platform=${PLATFORM:-linux/amd64,linux/arm64}
elif [[ $# != 0 ]]; then
    echo "Usage: build-container.sh [--push]" >&2
    exit 2
fi

revision=$(git rev-parse HEAD)
version=${FANCYLM_VERSION:-$(git describe --tags --match 'v[0-9]*' --always --dirty)}
docker buildx build "${output[@]}" --platform "$platform" --target engine-free \
    -f docker/fancylm.Containerfile -t "${IMAGE:-ghcr.io/thefancyrobot/fancylm:latest}" \
    --build-arg "FANCYLM_VERSION=$version" --build-arg "FANCYLM_REVISION=$revision" \
    --build-arg "FANCYLM_BUILD_DATE=$(git show -s --format=%cI HEAD)" .
