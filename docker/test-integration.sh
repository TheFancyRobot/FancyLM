#!/usr/bin/env bash
# Exercise the locally built router against an independent llama.cpp service.
set -euo pipefail

repo=ghcr.io/ggml-org/llama.cpp
devices=()
layers=0
case "${1:-}" in
    cpu) engine="$repo:server@sha256:9abaead7ab047ce5b15d20277e42436f0b6298323c2cd1bedf8732c7dda8226c" ;;
    rocm)
        engine="$repo:server-rocm@sha256:8686576d03d25f878b4ef975a7f71ef1df3851bd80ffa90f2b50b3c68c301bd8"
        if [[ ${ROCM_GPU:-0} == 1 ]]; then
            devices=(--device /dev/kfd --device /dev/dri -e ROCR_VISIBLE_DEVICES=0)
            layers=99
        fi ;;
    *) echo "Usage: test-integration.sh cpu|rocm" >&2; exit 2 ;;
esac

image=${IMAGE:-ghcr.io/thefancyrobot/fancylm:latest}
tmp=$(mktemp -d)
network=
backend=
router=
cleanup() {
    if [[ $? != 0 ]]; then
        for container in "$backend" "$router"; do
            [[ -z "$container" ]] || docker logs --tail 50 "$container" >&2
        done
    fi
    for container in "$backend" "$router"; do
        [[ -z "$container" ]] || docker rm -f "$container" >/dev/null
    done
    [[ -z "$network" ]] || docker network rm "$network" >/dev/null
    rm -rf "$tmp"
}
trap cleanup EXIT

# The release image must start offline with its own empty configuration.
docker run --rm --pull=never --network none --entrypoint sh "$image" -ec '
    test "$(id -u)" -ne 0
    kubeswap version
    kubeswap gc --config /etc/fancylm/config/config.yaml
    for bin in llama-server ik-llama-server sd-server whisper-server audiocpp_server vllm; do
        if command -v "$bin"; then exit 1; fi
    done
    test -z "$(find /app /opt /usr \( -name llama-server -o -name "libggml*.so*" -o -name "*.gguf" \) -print -quit)"
'
router=$(docker run -d --pull=never --network none "$image")
docker exec "$router" curl -fsS --retry 15 --retry-delay 1 --retry-connrefused http://localhost:8080/v1/models |
    jq -e '.data == []'
docker exec "$router" curl -fsSL -o /dev/null http://localhost:8080/ui/
docker rm -f "$router" >/dev/null
router=

curl -fsSL --retry 3 -o "$tmp/model.gguf" \
    https://huggingface.co/ggml-org/models/resolve/499bc8821c6b12b4e53c5bffcb21ec206f212d81/tinyllamas/stories260K.gguf
echo "270cba1bd5109f42d03350f60406024560464db173c0e387d91f0426d3bd256d  $tmp/model.gguf" | sha256sum -c -
cat > "$tmp/config.yaml" <<'YAML'
peers:
  engine:
    proxy: http://backend:8080
    models: [stories]
YAML
chmod 644 "$tmp/config.yaml" "$tmp/model.gguf"
network=$(docker network create --internal "fancylm-test-${tmp##*/}")
backend=$(docker run -d --network "$network" --network-alias backend "${devices[@]}" \
    -v "$tmp/model.gguf:/model.gguf:ro" "$engine" \
    -m /model.gguf --alias stories --host 0.0.0.0 --port 8080 -c 256 -t 2 -ngl "$layers" -lv 4)
router=$(docker run -d --pull=never --network "$network" \
    -v "$tmp/config.yaml:/etc/fancylm/config/config.yaml:ro" "$image")
docker exec "$router" curl -fsS --retry 30 --retry-delay 1 --retry-connrefused http://backend:8080/health
docker exec "$router" curl -fsS http://localhost:8080/v1/models | jq -e 'any(.data[]; .id == "engine/stories")'
docker exec "$router" curl -fsS --max-time 90 http://localhost:8080/v1/completions \
    -H 'Content-Type: application/json' \
    -d '{"model":"engine/stories","prompt":"Once upon a time","max_tokens":4,"temperature":0}' |
    jq -e '(.choices[0].text | type == "string" and length > 0) and .usage.completion_tokens > 0'
if [[ $layers != 0 ]]; then
    docker logs "$backend" >"$tmp/backend.log" 2>&1
    grep -Em1 'offloaded [1-9][0-9]*/[0-9]+ layers to GPU|layer [0-9]+ is assigned to device ROCm[0-9]+' "$tmp/backend.log"
fi

# Free the independently managed peer before exercising on-demand placement.
docker rm -f "$router" "$backend" >/dev/null
router=
backend=
mode=simulated
if [[ $layers != 0 ]]; then mode=rocm-gpu; fi
python3 "$(dirname "$0")/../scripts/test-docker-placement.py" "$image" "$engine" "$tmp/model.gguf" "$mode"
