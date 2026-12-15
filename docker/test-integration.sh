#!/usr/bin/env bash
# Exercise the locally built router against a separate inference server.
set -euo pipefail

repo=ghcr.io/ggml-org/llama.cpp
target=${1:-}
image=${IMAGE:-ghcr.io/thefancyrobot/fancylm:latest}
runtime=()
mode=simulated
offload=
case "$target" in
    cpu) engine="$repo:server@sha256:9abaead7ab047ce5b15d20277e42436f0b6298323c2cd1bedf8732c7dda8226c" ;;
    rocm)
        engine="$repo:server-rocm@sha256:8686576d03d25f878b4ef975a7f71ef1df3851bd80ffa90f2b50b3c68c301bd8"
        if [[ ${ROCM_GPU:-0} == 1 ]]; then
            runtime=(--device /dev/kfd --device /dev/dri -e ROCR_VISIBLE_DEVICES=0)
            offload=ROCm0
            mode=rocm-gpu
        fi ;;
    cuda|cuda-capacity)
        engine="$repo:server-cuda@sha256:1bee19406ea656879348cc0ac02cc5292d76a25e9d73afcc8c26e15871cca979"
        if [[ $target == cuda-capacity ]]; then
            : "${CUDA_FIT_IMAGE:?Set CUDA_FIT_IMAGE to a locally built server fitter image}"
            exec python3 -E "$(dirname "$0")/../scripts/test-docker-cuda-capacity.py" "$image" "$engine" "$CUDA_FIT_IMAGE"
        fi
        case ${CUDA_GPU:-0} in
            # Load the CUDA backend with NVIDIA's compatibility libraries on CPU runners.
            0) runtime=(-e LD_LIBRARY_PATH=/usr/local/cuda/compat:/usr/local/cuda/lib64) ;;
            1)
                runtime=(--gpus all)
                offload=CUDA0
                mode=cuda-gpu ;;
            *) echo "CUDA_GPU must be 0 or 1" >&2; exit 2 ;;
        esac ;;
    vulkan)
        engine="$repo:server-vulkan@sha256:26e167b6805863311ee5b5c37f53dc6c9a6d65d52d992f6c73efaa644a4d0025"
        case ${VULKAN_GPU:-0} in
            0) runtime=(-e VK_DRIVER_FILES=/usr/share/vulkan/icd.d/lvp_icd.json -e GGML_VK_VISIBLE_DEVICES=0) ;;
            1)
                runtime=(--device /dev/dri -e VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json)
                mode=vulkan-gpu ;;
            *) echo "VULKAN_GPU must be 0 or 1" >&2; exit 2 ;;
        esac
        offload=Vulkan0 ;;
    intel)
        engine="$repo:server-openvino@sha256:6ea77283f450823e6739ab4b5d74408932a93011ce62e3ba88649ac73d02ce10"
        runtime=(-e GGML_OPENVINO_DEVICE=CPU)
        offload=OPENVINO0 ;;
    vllm)
        engine="vllm/vllm-openai-cpu:v0.35.0-x86_64@sha256:5af55dea0e78377c16e1c54d328e6a39134d62ea6c88374fd6bebe2918977a35"
        runtime=(--shm-size=1g -e VLLM_CPU_KVCACHE_SPACE=1 -e VLLM_CPU_OMP_THREADS_BIND=nobind
            -e OMP_NUM_THREADS=2 -e HF_HUB_OFFLINE=1 -e VLLM_NO_USAGE_STATS=1) ;;
    *) echo "Usage: test-integration.sh cpu|rocm|cuda|cuda-capacity|vulkan|intel|vllm" >&2; exit 2 ;;
esac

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
    test -z "$(find /app /opt /usr \( -name llama-server -o -name "libggml*.so*" \
        -o -name "*.gguf" -o -name "*.safetensors" \) -print -quit)"
'
router=$(docker run -d --pull=never --network none "$image")
docker exec "$router" curl -fsS --retry 15 --retry-delay 1 --retry-connrefused http://localhost:8080/v1/models |
    jq -e '.data == []'
docker exec "$router" curl -fsSL -o /dev/null http://localhost:8080/ui/
docker rm -f "$router" >/dev/null
router=

if [[ $target == vllm ]]; then
    # Use a local safetensors checkpoint so the backend can run offline.
    model_url=https://huggingface.co/HuggingFaceTB/SmolLM2-135M/resolve/93efa2f097d58c2a74874c7e644dbc9b0cee75a2
    mkdir "$tmp/model"
    while read -r checksum file; do
        curl -fsSL --retry 3 -o "$tmp/model/$file" "$model_url/$file"
        echo "$checksum  $tmp/model/$file" | sha256sum -c -
    done < "$(dirname "$0")/smollm2-135m.sha256"
    runtime+=(-v "$tmp/model:/model:ro")
    args=(/model --served-model-name stories --host 0.0.0.0 --port 8080
        --dtype float32 --max-model-len 256 --max-num-seqs 2 --enforce-eager)
else
    curl -fsSL --retry 3 -o "$tmp/model.gguf" \
        https://huggingface.co/ggml-org/models/resolve/499bc8821c6b12b4e53c5bffcb21ec206f212d81/tinyllamas/stories260K.gguf
    echo "270cba1bd5109f42d03350f60406024560464db173c0e387d91f0426d3bd256d  $tmp/model.gguf" | sha256sum -c -
    chmod 644 "$tmp/model.gguf"
    runtime+=(-v "$tmp/model.gguf:/model.gguf:ro")
    args=(-m /model.gguf --alias stories --host 0.0.0.0 --port 8080 -c 256 -t 2 -lv 4)
    if [[ -n $offload ]]; then
        args+=(--device "$offload" -ngl 99)
    else
        args+=(-ngl 0)
    fi
fi

cat > "$tmp/config.yaml" <<'YAML'
peers:
  engine:
    proxy: http://backend:8080
    models: [stories]
    timeouts:
      # The first completion can take over a minute on CPU with vLLM.
      responseHeader: 180
YAML
chmod 644 "$tmp/config.yaml"
network=$(docker network create --internal "fancylm-test-${tmp##*/}")
backend=$(docker run -d --network "$network" --network-alias backend "${runtime[@]}" "$engine" "${args[@]}")
router=$(docker run -d --pull=never --network "$network" \
    -v "$tmp/config.yaml:/etc/fancylm/config/config.yaml:ro" "$image")
docker exec "$router" curl -fsS --retry 90 --retry-delay 2 --retry-connrefused \
    --retry-max-time 180 --max-time 5 http://backend:8080/health
if [[ $target == cuda ]]; then
    docker exec "$backend" grep -qF /app/libggml-cuda.so /proc/1/maps
elif [[ $target == vllm ]]; then
    docker exec "$router" curl -fsS http://backend:8080/v1/models |
        jq -e 'any(.data[]; .id == "stories" and .owned_by == "vllm")'
fi
docker exec "$router" curl -fsS --retry 15 --retry-delay 1 --retry-connrefused http://localhost:8080/v1/models |
    jq -e 'any(.data[]; .id == "engine/stories")'
docker exec "$router" curl -fsS --max-time 240 http://localhost:8080/v1/completions \
    -H 'Content-Type: application/json' \
    -d '{"model":"engine/stories","prompt":"Once upon a time","max_tokens":4,"temperature":0}' |
    jq -e '(.choices[0].text | type == "string" and length > 0) and
           (.usage.completion_tokens | type == "number" and . > 0)'
if [[ -n $offload ]]; then
    docker logs "$backend" >"$tmp/backend.log" 2>&1
    if [[ $mode == vulkan-gpu ]]; then
        grep -Em1 "using device $offload .*RADV .*\([[:xdigit:]]{4}:[[:xdigit:]]{2}:[[:xdigit:]]{2}\.[0-7]\)" "$tmp/backend.log"
    else
        grep -Fm1 "using device $offload " "$tmp/backend.log"
    fi
    grep -Em1 "offloaded [1-9][0-9]*/[0-9]+ layers to GPU|layer [0-9]+ is assigned to device $offload" "$tmp/backend.log"
fi

# The placement fixture exercises llama.cpp workers with the GGUF model.
if [[ $target == vllm ]]; then
    exit 0
fi
docker rm -f "$router" "$backend" >/dev/null
router=
backend=
python3 "$(dirname "$0")/../scripts/test-docker-placement.py" "$image" "$engine" "$tmp/model.gguf" "$mode"
