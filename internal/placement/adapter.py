"""Plan a cold start in the inference engine's environment. Input/output are JSON."""
import ctypes as C
from functools import lru_cache
import itertools
import json
import math
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

MIB = 1024 ** 2
CUDA_RUNTIME_MIB = 128


def pci(value):
    match = re.fullmatch(r"([\da-fA-F]{4,8}):([\da-fA-F]{2}:[\da-fA-F]{2}\.\d)", value)
    if match:
        return f"pci:{int(match[1], 16):04x}:{match[2].lower()}"
    return ""


def cuda_device(name):
    return re.fullmatch(r"CUDA[0-9]+", name) is not None


def ggml_devices(executable):
    # Query the device's PCI address from the same GGML build as the worker.
    # ggml_backend_dev_props (llama.cpp); reserve tail space for backend capabilities.
    class Props(C.Structure):
        _fields_ = [("name", C.c_char_p), ("description", C.c_char_p),
                    ("free", C.c_size_t), ("total", C.c_size_t), ("kind", C.c_int),
                    ("pci", C.c_char_p), ("tail", C.c_byte * 128)]

    binary = shutil.which(executable)
    if not binary:
        raise ValueError(f"{executable} is missing")
    directory = Path(binary).resolve().parent
    library = next((path for path in (directory / "libggml.so", directory.parent / "lib/libggml.so") if path.exists()), None)
    if library is None:
        raise ValueError("GGML shared library not found; set gpuPlacement.devices for llama.cpp")
    ggml = C.CDLL(str(library))
    ggml.ggml_backend_load_all_from_path(os.fsencode(library.parent))
    ggml.ggml_backend_dev_count.restype = C.c_size_t
    ggml.ggml_backend_dev_get.restype = C.c_void_p
    ggml.ggml_backend_dev_get.argtypes = [C.c_size_t]
    ggml.ggml_backend_dev_get_props.argtypes = [C.c_void_p, C.POINTER(Props)]
    result = {}
    for index in range(ggml.ggml_backend_dev_count()):
        props = Props()
        ggml.ggml_backend_dev_get_props(ggml.ggml_backend_dev_get(index), C.byref(props))
        if props.pci:
            physical = pci(props.pci.decode())
            if physical:
                result.setdefault(physical, props.name.decode())
    return result


def torch_devices():
    import torch
    hip = bool(torch.version.hip)
    mask = os.environ.get("HIP_VISIBLE_DEVICES") if hip else None
    if mask is None:
        mask = os.environ.get("CUDA_VISIBLE_DEVICES")
    torch.cuda.init()
    # torch loads the runtime from its own environment (including pip/ROCm wheels).
    lib = "libamdhip64.so" if hip else "libcudart.so"
    loaded = [line.split()[-1] for line in Path("/proc/self/maps").read_text().splitlines()
              if "/" + lib in line]
    runtime = C.CDLL(loaded[0] if loaded else lib)
    get_bus = getattr(runtime, "hipDeviceGetPCIBusId" if hip else "cudaDeviceGetPCIBusId")
    devices = {}
    for i in range(torch.cuda.device_count()):
        buf = C.create_string_buffer(64)
        if get_bus(buf, len(buf), i) == 0:
            devices[pci(buf.value.decode())] = mask.split(",")[i].strip() if mask else str(i)
    return devices, hip


def checkpoint_bytes(directory):
    index = directory / "model.safetensors.index.json"
    files = set(json.loads(index.read_text())["weight_map"].values()) if index.exists() else {"model.safetensors"}
    weights = 0
    for filename in files:
        shard = directory / filename
        with shard.open("rb") as reader:
            size = int.from_bytes(reader.read(8), "little")
            if not 0 < size <= min(shard.stat().st_size - 8, 100_000_000):
                raise ValueError(f"invalid safetensors header in {shard}")
            tensors = json.loads(reader.read(size))
        for key, tensor in tensors.items():
            if key == "__metadata__":
                continue
            if tensor["dtype"] not in {"F16", "BF16", "F32"}:
                raise ValueError(f"unsupported dense checkpoint dtype {tensor['dtype']}")
            weights += 2 * math.prod(tensor["shape"])
    if not weights:
        raise ValueError("no checkpoint weights found")
    return weights


def engine_plan(req):
    m = req["model"]
    engine, name, port = m["engine"], req["name"], str(req["port"])
    context, parallel = m["context"], m["parallel"]
    override = req.get("mapping") or {}
    if engine == "simulated":
        def simulated(cards, budgets):
            size = m["simulatedMiB"]
            total = sum(budgets)
            needs = [max(1, math.ceil(size * b / total)) for b in budgets]
            return needs, [m["executable"] or "./build/fake-model", "-listen", "127.0.0.1:" + port], {}
        return {d["id"]: d["id"] for d in req["cards"]}, simulated

    if engine == "llama.cpp":
        server = m["executable"] or "llama-server"
        mapping = override or ggml_devices(server)
        directory = Path(shutil.which(server) or server).parent
        fit = [m["fitExecutable"] or str(directory / "llama-fit-params")]
        if not m["fitExecutable"] and not Path(fit[0]).is_file() and (directory / "llama").is_file():
            fit = [str(directory / "llama"), "fit-params"]

        @lru_cache(maxsize=1)
        def supports_server_fit():
            try:
                help_text = subprocess.run([*fit, "--help"], capture_output=True, text=True, timeout=2)
            except (OSError, subprocess.TimeoutExpired):
                return False
            return help_text.returncode == 0 and re.search(
                r"(?m)^\s*--fit-server-print(?:\s|$)", help_text.stdout) is not None

        # The prototype profiles the ordinary text graph that llama-server fits.
        text_completion = not m["embedding"] and not any(
            key.startswith(("LLAMA_ARG_EMBEDDINGS", "LLAMA_ARG_POOLING", "LLAMA_ARG_RERANKING", "LLAMA_ARG_MMPROJ",
                            "LLAMA_ARG_SPEC_", "LLAMA_ARG_DRAFT_", "LLAMA_ARG_HF_REPO")) for key in os.environ)

        @lru_cache(maxsize=128)
        def probe(args, devices):
            result = None
            if len(devices) == 1 and cuda_device(devices[0]) and text_completion and supports_server_fit():
                result = subprocess.run([*fit, *args, "--fit-server-print"], capture_output=True, text=True)
            if result is None or result.returncode == 2:
                result = subprocess.run([*fit, *args, "--fit-print", "on"], capture_output=True, text=True)
            if result.returncode:
                raise ValueError(f"{fit} failed: {result.stderr[-800:].strip()}")
            # The fitter reports buffers without the CUDA runtime's allocations.
            estimates = {key: int(w) + int(kv) + int(work) + 3 + (CUDA_RUNTIME_MIB if cuda_device(key) else 0)
                         for key, w, kv, work in
                         re.findall(r"^(\S+)\s+(\d+)\s+(\d+)\s+(\d+)\s*$", result.stdout, re.M)}
            if any(d not in estimates for d in devices):
                raise ValueError("llama-fit-params omitted a selected device")
            return [estimates[d] for d in devices]

        def llama(cards, budgets):
            devices = tuple(mapping[d["id"]] for d in cards)
            if len({s.rstrip("0123456789") for s in devices}) > 1:
                return None
            args = ["-m", m["path"], "-c", str(context * parallel), "-np", str(parallel),
                    "-b", os.environ.get("LLAMA_ARG_BATCH", "512"),
                    "-ub", os.environ.get("LLAMA_ARG_UBATCH", "512"), "-ngl", "999", "--split-mode", "layer",
                    "--device", ",".join(devices)]
            split_args = ["--tensor-split", ",".join(map(str, budgets))] if len(cards) > 1 else []
            needs = probe(tuple(args + split_args), devices)
            if split_args and sum(needs) <= sum(budgets) and any(n > b for n, b in zip(needs, budgets)):
                # Layer rounding and per-device buffers skew a split based on free memory alone.
                split = [budget * (budget / need) for budget, need in zip(budgets, needs)]
                split_args = ["--tensor-split", ",".join(format(weight, ".9g") for weight in split)]
                needs = probe(tuple(args + split_args), devices)
            argv = [server, *args, *split_args, "--fit", "off", "--host", "127.0.0.1", "--port", port, "--alias", name]
            if m["embedding"]:
                argv += ["--embeddings"]
            return needs, argv, {}
        return mapping, llama

    # Bound the supported estimate to local, dense, 16-bit attention models.
    directory = Path(m["path"])
    meta = json.loads((directory / "config.json").read_text())
    if meta.get("model_type") not in {"llama", "mistral", "qwen2", "qwen3"} or meta.get("quantization_config"):
        raise ValueError("vLLM/SGLang placement supports dense unquantized Llama, Mistral, Qwen2 and Qwen3 checkpoints")
    weights = checkpoint_bytes(directory)
    heads = meta["num_attention_heads"]
    kv_heads = meta.get("num_key_value_heads", heads)
    dim = meta.get("head_dim") or meta["hidden_size"] // heads
    if override:
        import torch
        mapping, hip = override, bool(torch.version.hip)
    else:
        mapping, hip = torch_devices()

    def transformer(cards, budgets):
        width = len(cards)
        if (heads % width or (kv_heads % width and width % kv_heads)
                or len({d["name"] for d in cards}) != 1):
            return None
        kv_bytes = 4 * meta["num_hidden_layers"] * max(1, kv_heads // width) * dim * context * parallel
        # Allow for replicated tensors, engine buffers and startup peaks.
        wanted = math.ceil((weights * 1.10 / width + kv_bytes) / MIB) + 2048
        fraction = math.ceil(wanted / min(d["totalMiB"] for d in cards) * 10000) / 10000
        needs = [math.ceil(d["totalMiB"] * fraction) for d in cards]
        common = ["--host", "127.0.0.1", "--port", port, "--served-model-name", name]
        if engine == "vllm":
            args = ["-m", "vllm.entrypoints.openai.api_server", "--model", str(directory),
                    "--tensor-parallel-size", str(width), "--max-model-len", str(context), "--dtype", "half",
                    "--gpu-memory-utilization", str(fraction), "--max-num-seqs", str(parallel), "--enforce-eager"]
        else:
            args = ["-m", "sglang.launch_server", "--model-path", str(directory), "--tp-size", str(width),
                    "--context-length", str(context), "--dtype", "float16", "--disable-cuda-graph",
                    "--max-running-requests", str(parallel), "--max-total-tokens", str(context * parallel),
                    "--mem-fraction-static", str(fraction)]
        visible = ",".join(mapping[d["id"]] for d in cards)
        env = {"CUDA_VISIBLE_DEVICES": visible}
        if hip:
            env["HIP_VISIBLE_DEVICES"] = visible
        return needs, [sys.executable, *args, *common], env
    return mapping, transformer


def propose(req):
    mapping, estimate = engine_plan(req)
    cards = [d for d in req["cards"] if d["id"] in mapping and not d["stale"]]
    if not cards:
        raise ValueError("no engine device matched a fresh physical GPU reading; check gpuPlacement.devices")
    victims = []
    for reclaim in [None, *(req.get("idle") or [])]:
        if reclaim:
            victims.append(reclaim["model"])
            for d in cards:
                d["freeMiB"] = min(d["totalMiB"], d["freeMiB"] + reclaim["needs"].get(d["id"], 0))
        eligible = sorted((d for d in cards if d["freeMiB"] > req["margin"]),
                          key=lambda d: (-d["freeMiB"], d["id"]))
        for width in range(1, len(eligible) + 1):
            for group in itertools.combinations(eligible, width):
                budgets = [d["freeMiB"] - req["margin"] for d in group]
                proposal = estimate(group, budgets)
                if proposal is None:
                    continue
                needs, argv, env = proposal
                if all(0 < n <= b for n, b in zip(needs, budgets)):
                    selected = {d["id"]: n for d, n in zip(group, needs)}
                    relevant = [r["model"] for r in req.get("idle") or []
                                if r["model"] in victims and selected.keys() & r["needs"].keys()]
                    launch = {"needs": selected, "argv": argv, "env": env, "evict": relevant}
                    if req["model"]["engine"] == "llama.cpp":
                        launch["cudaCards"] = [card for card in selected if cuda_device(mapping[card])]
                    return launch
    return {}


if __name__ == "__main__":
    try:
        print(json.dumps(propose(json.load(sys.stdin))))
    except Exception as exc:
        sys.exit(str(exc))
