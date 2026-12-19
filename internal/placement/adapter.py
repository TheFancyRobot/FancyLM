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
import tempfile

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


# Profiles may be read-only and visible only inside the worker container.
# Create the adjusted copy there, keeping it available until the server exits.
POLYSTRATA_CONTEXT = """
import json, signal, subprocess, sys, tempfile
from pathlib import Path

context, mtp, parallel, reserve, *args = sys.argv[1:]
index = args.index("--config") + 1
profile = json.loads(Path(args[index]).read_text())
options = profile["args"]
if mtp in ("on", "off"):
    profile["drafting"] = "mtp" if mtp == "on" else "off"
    profile["mtp"] = mtp == "on"
options[options.index("--max-context") + 1] = context
if parallel == "2":
    profile["parallel"] = 2
    profile["drafting"] = "off"
    profile["mtp"] = False
    if "--vram-reserve-mib" in options:
        options[options.index("--vram-reserve-mib") + 1] = reserve
    else:
        options.extend(("--vram-reserve-mib", reserve))
if profile.pop("fancylm_managed", False):
    import os
    options[options.index("--resident-budget-gib") + 1] = os.environ.pop("FANCYLM_RESIDENT_GIB")
with tempfile.TemporaryDirectory(prefix="fancylm-") as directory:
    path = Path(directory) / "run.json"
    path.write_text(json.dumps(profile))
    args[index] = str(path)
    child = subprocess.Popen([sys.executable, *args])
    signal.signal(signal.SIGTERM, lambda sig, _: child.send_signal(sig))
    signal.signal(signal.SIGINT, lambda sig, _: child.send_signal(sig))
    sys.exit(child.wait())
"""


# The probe and worker have separate temporary filesystems. Rebuild the small
# metadata pack in each, using the same pinned image and read-only shards.
XOLOTL_PACK = """
import json, os, subprocess, sys, tempfile
from pathlib import Path

source, name, context, shards, directory, *server = sys.argv[1:]
root = Path(directory or tempfile.mkdtemp(prefix="fancylm-xolotl-"))
pack = root / "pack"
subprocess.run([sys.executable, "/xolotl/tools/dsv41/pack_gguf.py", "--model",
                str(Path(source).parent), "--out", str(pack), "--shards", *json.loads(shards)],
               stdout=sys.stderr, check=True)
profile = json.loads(Path("/xolotl/fancylm.json").read_text())
args = profile["args"]
args[args.index("--pack") + 1] = str(pack)
args[args.index("--max-context") + 1] = context
profile.update(model_name=name, tokenizer=str(pack / "tokenizer"))
path = root / "run.json"
path.write_text(json.dumps(profile))
if server:
    server[server.index("--config") + 1] = str(path)
    os.execv(sys.executable, [sys.executable, *server])
"""


def check_strata(model):
    label = "Xolotl" if model["engine"] == "xolotl" else "PolyStrata"
    # Validate before requesting any idle worker eviction. The profile can otherwise
    # override --gpu or change models after admission, invalidating the reservation.
    if not Path(model["executable"]).is_file():
        raise ValueError(f"placement.executable must point to {label} server.py")
    profile = json.loads(Path(model["path"]).read_text())
    conflicts = ("gpu_roles", "split_serve", "split_fallback", "user_args", "lazy_load", "switch_on_request")
    masks = ("HIP_VISIBLE_DEVICES", "ROCR_VISIBLE_DEVICES", "CUDA_VISIBLE_DEVICES")
    if (any(profile.get(k) for k in conflicts) or profile.get("hip_ordinal") is not None
            or profile.get("replicas", 1) != 1 or any(k in profile.get("env", {}) for k in masks)):
        raise ValueError(f"use a single {label} profile without device, replica or launch overrides")

    args = profile.get("args", [])

    parallel = model.get("parallel", 1)
    flags = {arg.split("=", 1)[0] for arg in args}
    if (profile.get("layer_split", "auto") != "auto" or profile.get("parallel", 1) not in (1, parallel)
            or flags.intersection(("--layer-split", "--peer-device", "--gpu", "--split-skip-if-fits"))
            or profile.get("split_skip_if_fits")):
        raise ValueError("Use automatic layer splitting and configure slots with placement.parallel")

    def option(flag):
        if args.count(flag) != 1 or args[-1] == flag:
            raise ValueError(f"{label} profile requires one {flag} value")
        value = args[args.index(flag) + 1]
        if not value or value.startswith("--"):
            raise ValueError(f"missing {label} {flag} value")
        return value

    if int(option("--max-context")) != model["context"] and not model.get("overrideContext"):
        raise ValueError(f"{label} --max-context must match placement.context")
    if model["engine"] == "xolotl":
        option("--pack")
        if profile.get("arch") != "deepseek41":
            raise ValueError("Xolotl requires a deepseek41 run profile")
        return profile
    if model.get("mtp") == "on" and "--mtp" not in args and "--model" not in args:
        raise ValueError("PolyStrata MTP needs a prepared draft")
    if "--model" in args:
        option("--model")
        if "--draft-model" in args:
            option("--draft-model")
    elif "--mtp" in args or profile.get("drafting") == "mtp" or "--pack" not in args:
        if profile.get("drafting", "auto") not in ("auto", "mtp") or profile.get("mtp") is False:
            raise ValueError("PolyStrata profile disables MTP or selects a different drafter")
        option("--mtp")
        if int(option("--spec")) < 2:
            raise ValueError("PolyStrata MTP requires --spec >= 2")
    if parallel == 2:
        if flags.intersection(("--batch", "--slots", "--parallel")):
            raise ValueError("Configure Qwen4 slots with placement.parallel")
        if model.get("gpuCount", 0) > 1 or model.get("minGpuCount", 0) > 1:
            raise ValueError("Two-slot PolyStrata requires one GPU")
        if profile.get("fancylm_managed") or "--pack" in flags or profile.get("vision") or flags.intersection((
                "--basinkv", "--kv-block-cache", "--kv-grow", "--kv-resident", "--vision",
                "--draft-model", "--mtp", "--batch-mtp")) or model.get("mtp") == "on":
            raise ValueError("Two-slot Qwen4 requires a native text profile without drafting or KV offload")
        source = Path(profile.get("cwd") or ".") / option("--model")
        meta = gguf_metadata(str(source)) or {}
        if (meta.get(b"architecture"), meta.get(b"block_count"), meta.get(b"embedding_length"),
                meta.get(b"expert_count")) != (b"qwen4exp", 41, 2048, 256):
            raise ValueError("Two-slot PolyStrata requires a Qwen4-35B-A3B GGUF")
        if option("--kv") != "q8_0" or "--kv-whole" not in args:
            raise ValueError("Two-slot Qwen4 requires --kv q8_0 and --kv-whole")
    elif parallel != 1:
        raise ValueError("PolyStrata supports one or two slots")
    return profile


def strata_devices(profile, engine):
    # Resolve ordinals inside the worker environment. Monitor indices can be
    # reversed relative to the order reported by the HIP runtime.
    backend = profile.get("backend", "cuda")
    libraries = {"hip": ["libamdhip64.so", "libamdhip64.so.7", "libamdhip64.so.6"],
                 "cuda": ["libcudart.so", "libcudart.so.13", "libcudart.so.12"]}
    directory = Path(profile.get("exe", "")).parent
    for name in libraries.get(backend, []):
        for path in (directory / name, name):
            try:
                runtime = C.CDLL(str(path))
            except OSError:
                continue
            count = C.c_int()
            if getattr(runtime, backend + "GetDeviceCount")(C.byref(count)) != 0:
                continue
            address = C.create_string_buffer(64)
            devices = {}
            for ordinal in range(count.value):
                if getattr(runtime, backend + "DeviceGetPCIBusId")(address, len(address), ordinal) == 0:
                    key = pci(address.value.decode())
                    if key:
                        devices[key] = str(ordinal)
            if devices:
                return devices
    raise ValueError(f"cannot discover {engine} GPUs, check the runtime or set gpuPlacement.devices.{engine}")


def available_ram_mib():
    try:
        available = next(int(row.split()[1]) // 1024 for row in Path("/proc/meminfo").read_text().splitlines()
                         if row.startswith("MemAvailable:"))
        limit = Path("/sys/fs/cgroup/memory.max")
        if limit.exists():
            maximum = limit.read_text().strip()
            if maximum != "max":
                used = int(limit.with_name("memory.current").read_text())
                available = min(available, (int(maximum) - used) // MIB)
        return max(0, available)
    except (OSError, StopIteration, ValueError, IndexError):
        return 0


def checkpoint_files(weights):
    # A run profile can list the first GGUF alone or repeat parts as --shard.
    seen = set()
    for path in weights:
        if path in seen:
            continue
        split = re.fullmatch(r"(.+)-(\d{5})-of-(\d{5}\.gguf)", path.name, re.I)
        if not split:
            seen.add(path)
            continue
        count = int(split[3][:5])
        if not 1 <= int(split[2]) <= count:
            raise ValueError(f"invalid GGUF split filename: {path.name}")
        for i in range(1, count + 1):
            shard = path.with_name(f"{split[1]}-{i:05d}-of-{split[3]}")
            if not shard.is_file() or not shard.stat().st_size:
                raise ValueError(f"missing or empty GGUF shard: {shard.name}")
            seen.add(shard)
    return seen


def xolotl_size_mib(profile, context):
    args = profile["args"]
    pack = Path(profile.get("cwd") or ".") / args[args.index("--pack") + 1]
    metadata = dict(line.split(maxsplit=1) for line in (pack / "ds4.txt").read_text().splitlines()
                    if line.startswith(("model_dir ", "format ")))
    if metadata.get("format") != "gguf" or not metadata.get("model_dir"):
        raise ValueError("Xolotl needs a DeepSeek GGUF pack with model_dir in ds4.txt")
    root = Path(metadata["model_dir"])
    sizes = {}
    total = 0
    with (pack / "tensors.txt").open() as stream:
        for line in stream:
            if line.startswith("file "):
                _, index, name = line.strip().split(maxsplit=2)
                path = root / name
                if not path.is_file() or not (size := path.stat().st_size):
                    raise ValueError(f"missing or empty Xolotl shard: {path}")
                sizes[index] = size
            elif line.startswith("t "):
                _, name, _, index, offset, length, *_ = line.split()
                start, size = int(offset), int(length)
                if start < 0 or size <= 0 or start + size > sizes.get(index, 0):
                    raise ValueError(f"Xolotl tensor {name} exceeds shard {index}, check the pack and shards")
                # Engram rows are fetched on demand, even with CPU experts in RAM.
                if not name.endswith(".engram.embed.weight"):
                    total += size
    if not total:
        raise ValueError("empty Xolotl tensor manifest")
    return math.ceil(total / MIB) + math.ceil(context / 32)


def polystrata_kv_mib(context, parallel):
    if parallel == 2:
        # strata-poly allocates a solo sequence plus the two batch slots. Allow
        # 16 KiB/token per sequence for Qwen4's q8_0 KV and sparse attention index.
        return math.ceil(context * (parallel + 1) / 64)
    return math.ceil(context / 32)


def polystrata_size_mib(profile, context, parallel=1):
    args = profile["args"]
    cwd = Path(profile.get("cwd") or ".")

    def files(flag):
        return [cwd / args[i + 1] for i, arg in enumerate(args) if arg == flag]

    weights = files("--model") + files("--shard")
    size = 0
    if "--pack" in args:
        pack, = files("--pack")
        weights.append(pack / "dense.bin")
        # Native experts reference slices of GGUF shards. Counting the whole
        # source checkpoint would include tensors the engine never loads.
        manifest = pack / "native_experts.txt"
        if manifest.exists():
            with manifest.open() as stream:
                match = re.search(r"\btotal (\d+)", stream.readline())
            if not match:
                raise ValueError("cannot size PolyStrata native experts, set placement.gpuCount")
            size += int(match[1])
        else:
            weights.append(pack / "experts.bin")
    if not weights:
        raise ValueError("automatic PolyStrata placement needs --pack or --model, or set placement.gpuCount")
    drafts = files("--draft-model") + files("--mtp")
    ple = files("--ple-gguf")
    if ple:
        # The native Qwen4 loader skips automatic shard discovery with an
        # external PLE table. Any additional trunk shards must be explicit.
        weights = set(weights + ple)
        if not all(path.is_file() and path.stat().st_size for path in weights):
            raise ValueError("Missing Qwen4 trunk shard or external PLE table")
        weights.update(checkpoint_files(drafts))
    else:
        weights = checkpoint_files(weights + drafts)
    for path in weights:
        if path.is_dir():
            size += sum(f.stat().st_size for f in path.rglob("*") if f.is_file())
        else:
            size += path.stat().st_size
    # Approximate KV allowance for the compressed-cache profiles. The engine
    # makes the final layer and expert allocation at startup.
    return math.ceil(size / MIB) + polystrata_kv_mib(context, parallel)


def verify_env(profile, cards, mtp):
    # PolyStrata #649. Keep every V620 stage on the same coherent HIP
    # handshake, even when an individual stage fits all experts in VRAM.
    args = profile["args"]
    if (profile.get("backend") != "hip" or "--pack" not in args or "--mtp" not in args
            or len(cards) < 2 or not all(re.search(r"\b(V620|0x73a1)\b", d["name"], re.I) for d in cards)):
        return {}
    defaults = {"STRATA_VERIFY_COHERENT": "1", "STRATA_DOORBELL_STORE": "1",
                "STRATA_VERIFY_ALL_RESIDENT": "0", "STRATA_VERIFY_TRACE": "1"}
    # Limit concurrent HIP queues and avoid SDMA transfers during split MTP
    # verification on gfx1030 (ROCm/TheRock#9306). The profile still has
    # --mtp when the dashboard disables drafting at launch.
    if mtp != "off":
        defaults.update(GPU_MAX_HW_QUEUES="2", HSA_ENABLE_SDMA="0")
    return {k: v for k, v in defaults.items() if k not in os.environ and k not in (profile.get("env") or {})}


def polystrata_reserve(profile, total, need):
    args = profile["args"]
    reserve = int(args[args.index("--vram-reserve-mib") + 1]) if "--vram-reserve-mib" in args else 0
    return max(reserve, total - need)


def strata_plan(req):
    model = req["model"]
    profile = check_strata(model)
    mapping = req.get("mapping") or strata_devices(profile, model["engine"])
    maximum = model.get("gpuCount", 0)
    minimum = model.get("minGpuCount") or maximum or 1
    margin = req["margin"]
    args = profile["args"]
    parallel = model.get("parallel", 1)
    xolotl = model["engine"] == "xolotl"
    flag = "--reserve-mib" if xolotl else "--vram-reserve-mib"
    reserve = int(args[args.index(flag) + 1]) if flag in args else 0
    if xolotl:
        target = xolotl_size_mib(profile, model["context"])
    elif not maximum or parallel == 2:
        target = polystrata_size_mib(profile, model["context"], parallel)
    if not maximum or parallel == 2:
        offload = max(0, available_ram_mib() - 16 * 1024)
    # Host offload can hold weights, but cannot satisfy the resident KV
    # or Qwen4's fixed GPU allocations and workspace.
    floor = 6144 + polystrata_kv_mib(model["context"], parallel) if parallel == 2 else 0

    def min_free(card, need):
        reserve = polystrata_reserve(profile, card["totalMiB"], need)
        return max(need + margin, reserve + max(floor, target - offload))

    def select(cards):
        selected = []
        capacity = 0
        for card in cards:
            # Expert caching can fill a card. Allow a small desktop/driver
            # footprint, but avoid sharing with a busy worker by default.
            total = card["totalMiB"]
            need = model.get("vramMiB") or total - margin - min(1024, total // 32)
            if parallel == 2:
                if card["freeMiB"] >= min_free(card, need):
                    return [(card, need)]
                continue
            if card["freeMiB"] < need + margin:
                continue
            usable = min(need, card["freeMiB"] - reserve)
            if usable <= 0:
                continue
            selected.append((card, need))
            capacity += usable
            if maximum:
                if len(selected) == maximum:
                    break
            elif len(selected) >= minimum and capacity >= target:
                break
        if len(selected) < minimum or (not maximum and capacity + offload < target):
            return []
        return selected

    return mapping, select, profile, min_free if parallel == 2 else None


def cuda_mask(devices):
    indices = [int(device[4:]) for device in devices]
    inherited = os.environ.get("CUDA_VISIBLE_DEVICES")
    if inherited is None:
        return ",".join(map(str, indices))
    mask = [entry.strip() for entry in inherited.split(",")]
    if max(indices) >= len(mask) or not all(mask[i] and mask[i] != "-1" for i in indices):
        raise ValueError("cannot resolve CUDA devices within the inherited visibility mask")
    return ",".join(mask[i] for i in indices)


def llama_devices(devices):
    # --device alone lets HIP initialize cards owned by another worker.
    # A visibility mask renumbers the chosen GPUs inside both subprocesses.
    if not all(re.fullmatch(r"ROCm[0-9]+", d) for d in devices):
        return devices, None
    inherited = os.environ.get("HIP_VISIBLE_DEVICES", os.environ.get("CUDA_VISIBLE_DEVICES"))
    indices = [int(d[4:]) for d in devices]
    if inherited is not None:
        mask = inherited.split(",")
        if max(indices) >= len(mask) or not all(s.strip().isdigit() for s in mask):
            raise ValueError("cannot resolve ROCm devices within the inherited visibility mask")
        indices = [int(mask[i]) for i in indices]
    visible = sorted(indices)
    return tuple(f"ROCm{visible.index(i)}" for i in indices), ",".join(map(str, visible))


@lru_cache(maxsize=1)
def gguf_metadata(path):
    # Read only scalar metadata. Tokenizer arrays and tensor data can be many GiB.
    widths = (1, 1, 2, 2, 4, 4, 4, 1, 0, 0, 8, 8, 8)
    try:
        with open(path, "rb") as f:
            def integer(size):
                data = f.read(size)
                if len(data) != size:
                    raise EOFError
                return int.from_bytes(data, "little")

            if f.read(4) != b"GGUF" or integer(4) not in (2, 3):
                return None
            integer(8)
            count = integer(8)
            values = {}
            for _ in range(min(count, 8192)):
                size = integer(8)
                if size > 1024 or f.tell() > 64 * MIB:
                    break
                key = f.read(size)
                kind = integer(4)
                if kind == 8:
                    length = integer(8)
                    if key == b"general.architecture" and length <= 64:
                        values[b"architecture"] = f.read(length)
                    else:
                        f.seek(length, 1)
                elif kind == 9:
                    item, length = integer(4), integer(8)
                    if item == 8 and length <= 4096:
                        for _ in range(length):
                            f.seek(integer(8), 1)
                        continue
                    if item >= len(widths) or not widths[item]:
                        break
                    f.seek(widths[item] * length, 1)
                elif kind < len(widths):
                    value = integer(widths[kind])
                    if key.endswith((b".block_count", b".expert_count", b".nextn_predict_layers", b".embedding_length")):
                        values[key.rsplit(b".", 1)[1]] = value
                else:
                    break
            layers = values.get(b"block_count", 0)
            if 0 < layers <= 1024:
                return values
    except (OSError, EOFError, OverflowError):
        pass
    return None


def gguf_layers(path):
    meta = gguf_metadata(path)
    if meta:
        return meta[b"block_count"], meta.get(b"expert_count", 0) > 1


def hybrid_fit(model, budgets, measure, supports):
    layout = gguf_layers(model["path"])
    if not layout or model.get("embedding"):
        return None
    layers, moe = layout
    flag = "--n-cpu-moe" if moe else "--n-cpu-ffn"
    if not supports(flag):
        return None
    available = available_ram_mib()
    limit = min(model.get("ramMiB") or available, available - max(4096, available // 8))
    if limit <= 0:
        return None
    # Find the fewest host layers that fit. A single layer can be much larger
    # than the shortfall, so always remeasure the actual placement.
    best = None
    low, high = 1, layers
    while low <= high:
        n = (low + high) // 2
        fit = measure([flag, str(n)])
        if not fit or fit[1] is None:
            return None
        needs, host, args = fit
        if host > limit:
            high = n - 1
        elif any(need > budget for need, budget in zip(needs, budgets)):
            low = n + 1
        else:
            best = n, needs, host, args
            high = n - 1
    if best is None:
        return None

    n, needs, host, args = best
    baseline = measure([])
    if baseline[1] is None or host <= baseline[1]:
        return None
    cache = 0
    cap = model.get("expertCacheMiB")
    if moe and cap != 0 and supports("--moe-cache-mib"):
        # Leave some extra layers on the host for a useful hot-expert pool.
        # If the runtime rejects the cache, retain the minimal static split.
        extra = max(1, layers // 4)
        if cap is not None:
            # A small user cap should not push a quarter of the model out of VRAM.
            per_layer = max(1, (host - baseline[1]) // n)
            extra = min(extra, (cap + per_layer - 1) // per_layer)
        count = min(layers, n + extra)
        for k in dict.fromkeys((count, n)):
            options = [flag, str(k)]
            plain = measure(options)
            if not plain or plain[1] is None or plain[1] > limit:
                continue
            room = sum(budgets) - sum(plain[0])
            size = min(cap if cap is not None else room, room * 9 // 10, plain[1])
            for _ in range(3):
                if size < 64:
                    break
                cached = measure(options + ["--moe-cache-mib", str(size)])
                if not cached or cached[1] is None or cached[1] > limit:
                    break
                # Current fitters charge cache buffers as context memory.
                # Reject a build that parses the option but ignores the cache.
                if sum(cached[0]) <= sum(plain[0]):
                    break
                if all(0 < v <= b for v, b in zip(cached[0], budgets)):
                    needs, host, args = cached
                    n, cache = k, size
                    break
                size //= 2
            if cache:
                break
    return needs, args, {"cpuLayers": n, "hostMiB": host, "cacheMiB": cache, "moe": moe}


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
        def help_text(command):
            try:
                result = subprocess.run([*command, "--help"], capture_output=True, text=True, timeout=15)
                return result.stdout + result.stderr if not result.returncode else ""
            except (OSError, subprocess.TimeoutExpired):
                return ""

        ik = req.get("ik", False)
        draft = m.get("draftModel")
        drafting = m.get("mtp") == "on"
        draft_mib = 0
        if drafting:
            if draft:
                if not Path(draft).is_file():
                    raise ValueError("MTP draftModel is missing from the fitter mount")
                draft_mib = math.ceil(Path(draft).stat().st_size / MIB) + 512
            elif not (gguf_metadata(m["path"]) or {}).get(b"nextn_predict_layers"):
                raise ValueError("MTP requires a GGUF with an embedded head or placement.draftModel")
            if not ik and "draft-mtp" not in help_text((server,)):
                raise ValueError("this llama.cpp server does not support draft-mtp")

        def supports(flag):
            if ik and flag == "--n-cpu-ffn":
                return False
            return all(flag in help_text(cmd).split() for cmd in (tuple(fit), (server,)))

        @lru_cache(maxsize=128)
        def probe(args, devices, visible):
            env = dict(os.environ, HIP_VISIBLE_DEVICES=visible) if visible is not None else None
            result = None
            if len(devices) == 1 and cuda_device(devices[0]) and text_completion and not (drafting or ik) and supports_server_fit():
                result = subprocess.run([*fit, *args, "--fit-server-print"], capture_output=True, text=True, env=env)
            if result is None or result.returncode == 2:
                result = subprocess.run([*fit, *args, "--fit-print", "on"], capture_output=True, text=True, env=env)
            if result.returncode:
                raise ValueError(f"{fit} failed: {result.stderr[-800:].strip()}")
            # The fitter reports buffers without the CUDA runtime's allocations.
            estimates = {key: int(w) + int(kv) + int(work) + 3 + (CUDA_RUNTIME_MIB if cuda_device(key) else 0)
                         for key, w, kv, work in
                         re.findall(r"^(\S+)\s+(\d+)\s+(\d+)\s+(\d+)\s*$", result.stdout, re.M)}
            if any(d not in estimates for d in devices):
                raise ValueError("llama-fit-params omitted a selected device")
            return [estimates[d] for d in devices], estimates.get("Host")

        def llama(cards, budgets, hybrid=False):
            devices = tuple(mapping[d["id"]] for d in cards)
            if len({s.rstrip("0123456789") for s in devices}) > 1:
                return None
            devices, visible = llama_devices(devices)
            if ik and not visible and not all(cuda_device(d) for d in devices):
                raise ValueError("ik_llama.cpp requires CUDA or ROCm")
            if draft_mib:
                budgets = [b - draft_mib for b in budgets]
                if min(budgets) <= 0:
                    return None
            args = ["-m", m["path"], "-c", str(context * parallel), "-np", str(parallel),
                    "-b", os.environ.get("LLAMA_ARG_BATCH", "512"),
                    "-ub", os.environ.get("LLAMA_ARG_UBATCH", "512"), "-ngl", os.environ.get("LLAMA_ARG_N_GPU_LAYERS", "999"), "--split-mode", "layer",
                    "--device", ",".join(devices)]
            split_args = ["--tensor-split", ",".join(map(str, budgets))] if len(cards) > 1 else []
            def measure(options):
                split = split_args
                try:
                    needs, host = probe(tuple(args + split + options), devices, visible)
                    if split and sum(needs) <= sum(budgets) and any(n > b for n, b in zip(needs, budgets)):
                        weights = [b * (b / n) for b, n in zip(budgets, needs)]
                        split = ["--tensor-split", ",".join(format(w, ".9g") for w in weights)]
                        needs, host = probe(tuple(args + split + options), devices, visible)
                    return needs, host, args + split + options
                except ValueError:
                    if not options:
                        raise
                    return None

            details = None
            if hybrid:
                proposal = hybrid_fit(m, budgets, measure, supports)
                if not proposal:
                    return None
                needs, launch_args, details = proposal
            else:
                needs, _, launch_args = measure([])
            env = {"HIP_VISIBLE_DEVICES": visible} if visible is not None else {}
            if ik:
                # The fork distributes CPU experts across GPUs. Avoid reusing
                # the upstream fitter's asymmetric layer split or device names.
                for flag in ("--device", "--tensor-split"):
                    if flag in launch_args:
                        i = launch_args.index(flag)
                        del launch_args[i:i+2]
                if visible is None:
                    env["CUDA_VISIBLE_DEVICES"] = cuda_mask(devices)
                launch_args += ["--jinja", "-fa", "on", "--swa-compress"]
                if drafting:
                    launch_args += ["--spec-type", "mtp:n_max=4", "-ngld", "999"]
                    if draft:
                        launch_args += ["-md", draft]
                # The fitter is a different build. Reserve each card exclusively.
                if any(n > b for n, b in zip(needs, budgets)):
                    return None
                needs = budgets
            else:
                launch_args += ["--fit", "off"]
                if drafting:
                    launch_args += ["--spec-type", "draft-mtp", "--spec-draft-n-max", "4"]
                    if draft:
                        target = max(range(len(needs)), key=lambda i: budgets[i] - needs[i])
                        launch_args += ["--spec-draft-model", draft, "--spec-draft-ngl", "999",
                                        "--spec-draft-device", devices[target]]
            needs = [n + draft_mib for n in needs]
            argv = [server, *launch_args, "--host", "127.0.0.1", "--port", port, "--alias", name]
            if m["embedding"]:
                argv += ["--embeddings"]
            return needs, argv, env, details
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


def openvino_plan(req):
    import openvino as ov
    import openvino_genai
    import openvino_tokenizers

    versions = (ov.__version__, openvino_genai.__version__, openvino_tokenizers.__version__)
    if tuple(v.split("-")[0] for v in versions) != ("2026.5.1", "2026.5.1.0", "2026.5.1.0"):
        raise ValueError("OpenVINO CPU requires the matched 2026.5.1 runtime, GenAI and tokenizer packages")
    if "Intel" not in ov.Core().get_property("CPU", "FULL_DEVICE_NAME"):
        raise ValueError("OpenVINO CPU placement is validated for Intel CPUs only")
    m = req["model"]
    root = Path(m["path"]).parent
    meta = json.loads((root / "config.json").read_text())
    export = json.loads((root / "openvino_config.json").read_text())
    text = meta.get("text_config", {})
    if (export.get("dtype") != "int4" or
            export.get("quantization_config", {}).get("processor") != "google/gemma-4-E2B-it-qat-q4_0-unquantized"
            or text.get("model_type") != "gemma4_text" or text.get("pad_token_id") != 0
            or text.get("max_position_embeddings", 0) < m["context"]):
        raise ValueError("Expected the Gemma 4 E2B IT QAT INT4 export at a supported context")
    weights = 0
    for part in ("language_model", "text_embeddings_model", "text_embeddings_per_layer_model",
                 "vision_embeddings_model", "tokenizer", "detokenizer"):
        for suffix in ("xml", "bin"):
            weights += (root / f"openvino_{part}.{suffix}").stat().st_size
    # Allow FP32 K/V, compilation and prefill workspace plus host headroom.
    independent = text["num_hidden_layers"] - text["num_kv_shared_layers"]
    if independent != 15:
        raise ValueError("Unexpected OpenVINO KV layout")
    kv = 2 * independent * text["num_key_value_heads"] * text["global_head_dim"] * 4
    memory = math.ceil((weights + kv * m["context"]) / MIB) + 6144
    if available_ram_mib() < memory + 2048:
        return {}
    return {"needs": {}, "memoryMiB": memory, "argv": [sys.executable, str(root), req["name"], str(req["port"]), str(m["context"])]}


def propose(req):
    model = req["model"]
    if model["engine"] == "xolotl" and model["path"].lower().endswith(".gguf"):
        first = Path(model["path"])
        shards = sorted(p.name for p in checkpoint_files([first]))
        prepare = ["-c", XOLOTL_PACK, str(first), req["name"], str(model["context"]), json.dumps(shards)]
        with tempfile.TemporaryDirectory() as directory:
            subprocess.run([sys.executable, *prepare, directory], check=True)
            prepared = dict(model, path=str(Path(directory) / "run.json"), overrideContext=False)
            launch = plan_worker(dict(req, model=prepared))
            if launch:
                argv = launch["argv"]
                argv[argv.index("--config") + 1] = str(first)
                argv[1:1] = [*prepare, ""]
            return launch
    return plan_worker(req)


def plan_worker(req):
    model = req["model"]
    if model["engine"] == "openvino":
        return openvino_plan(req)
    strata = model["engine"] in ("polystrata", "xolotl")
    if strata:
        mapping, select, profile, min_free = strata_plan(req)
    else:
        mapping, estimate = engine_plan(req)
    cards = [d for d in req["cards"] if d["id"] in mapping and not d["stale"]]
    if not cards:
        raise ValueError("no engine device matched a fresh physical GPU reading; check gpuPlacement.devices")
    # Rank whole workers by their full footprint, including devices this
    # engine cannot use. Input order breaks ties by least recent activity.
    idle = sorted(req.get("idle") or [], key=lambda r: sum(r["needs"].values()))
    free = {d["id"]: d["freeMiB"] for d in cards}
    victims = []
    released = set()
    # Respect explicit backend placement even when supplied by a named runtime.
    manual = any("LLAMA_ARG_" + key in os.environ for key in (
        "CPU_MOE", "N_CPU_MOE", "N_CPU_FFN", "OVERRIDE_TENSOR", "MOE_CACHE_MIB", "GPU_LAYERS", "N_GPU_LAYERS"))
    mode = model.get("hybrid") or "auto"
    if model["engine"] != "llama.cpp" or manual or model.get("embedding"):
        mode = "gpu"
    for reclaim in [None, *idle]:
        if reclaim:
            victims.append(reclaim)
            released.add(reclaim["model"])
            for d in cards:
                d["freeMiB"] = min(d["totalMiB"], d["freeMiB"] + reclaim["needs"].get(d["id"], 0))
        eligible = sorted((d for d in cards if d["freeMiB"] > req["margin"]
                           and (not d.get("heldBy") or d["heldBy"] in released)),
                          key=lambda d: (-d["freeMiB"], d["id"]))
        if strata:
            chosen = select(eligible)
            selected = {card["id"]: need for card, need in chosen}
            if not selected:
                continue
            devices = ",".join(mapping[key] for key in selected)
            backend = "xolotl" if model["engine"] == "xolotl" else "strata"
            argv = [sys.executable, model["executable"], "--engine", backend, "--config", model["path"],
                    "--host", "127.0.0.1", "--port", str(req["port"]), "--gpu", devices, "--offline", "--idle-unload", "0"]
            parallel = model.get("parallel", 1)
            reserve = 0
            if parallel == 2:
                card, need = chosen[0]
                reserve = polystrata_reserve(profile, card["totalMiB"], need)
            if parallel == 2 or model.get("overrideContext") or model.get("mtp") in ("on", "off"):
                argv[1:1] = ["-c", POLYSTRATA_CONTEXT, str(model["context"]), model.get("mtp", "auto"),
                             str(parallel), str(reserve)]
            env = verify_env(profile, [d for d in eligible if d["id"] in selected], model.get("mtp"))
            if profile.get("fancylm_managed") and model.get("overrideContext"):
                available = available_ram_mib() // 1024
                budget = 52 if len(selected) == 1 and available >= 68 else 40
                env["FANCYLM_RESIDENT_GIB"] = str(max(1, min(budget, available - 16)))
        else:
            fit = None
            if mode != "hybrid":
                fit = first_fit(eligible, req["margin"], estimate)
            if fit is None and mode != "gpu":
                fit = first_fit(eligible, req["margin"], estimate, hybrid=True)
            if fit is None:
                continue
            selected, argv, env, details = fit
        # A prefix may include unrelated workers or redundant allocations on
        # the same card. Remove a victim only if every selected GPU still fits.
        owners = {d.get("heldBy") for d in eligible if d["id"] in selected}
        slack = {key: free[key] - req["margin"] - size for key, size in selected.items()}
        for worker in victims:
            for key in slack:
                slack[key] += worker["needs"].get(key, 0)
        relevant = []
        for worker in reversed(victims):
            needs = worker["needs"]
            keep = worker["model"] in owners or any(needs.get(k, 0) > v for k, v in slack.items())
            if not keep and strata:
                # A per-card margin is insufficient for profiles with a larger
                # reserve or an aggregate weight budget across the split.
                trial = [dict(d, freeMiB=min(d["totalMiB"], selected[d["id"]] + req["margin"]
                              + slack[d["id"]] - needs.get(d["id"], 0)))
                         for d in eligible if d["id"] in selected]
                keep = len(select(trial)) != len(selected)
            if keep:
                relevant.append(worker["model"])
            else:
                for key in slack:
                    slack[key] -= needs.get(key, 0)
        relevant.reverse()
        launch = {"needs": selected, "argv": argv, "env": env, "evict": relevant}
        if model["engine"] == "polystrata" and min_free is not None:
            launch["minFreeMiB"] = {card["id"]: min_free(card, need) for card, need in chosen}
        if model["engine"] == "llama.cpp":
            if details:
                launch["hybrid"] = details
            launch["cudaCards"] = [card for card in selected if cuda_device(mapping[card])]
        return launch
    return {}


def first_fit(eligible, margin, estimate, hybrid=False):
    widths = range(1, len(eligible) + 1)
    for width in reversed(widths) if hybrid else widths:
        for group in itertools.combinations(eligible, width):
            budgets = [d["freeMiB"] - margin for d in group]
            proposal = estimate(group, budgets, True) if hybrid else estimate(group, budgets)
            if proposal is None:
                continue
            needs, argv, env, *details = proposal
            if all(0 < n <= b for n, b in zip(needs, budgets)):
                return {d["id"]: n for d, n in zip(group, needs)}, argv, env, details[0] if details else None


if __name__ == "__main__":
    try:
        print(json.dumps(propose(json.load(sys.stdin))))
    except Exception as exc:
        sys.exit(str(exc))
