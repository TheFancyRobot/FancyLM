"""Exercise CUDA admission with the stock and opt-in server fitters."""

from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
from threading import Barrier
import time
from uuid import uuid4


ANCHOR = "qwen2.5-7b-instruct-q4_k_m-00001-of-00002.gguf"
CANDIDATE = "qwen2.5-0.5b-instruct-q4_k_m.gguf"
QWEN_7B = "Qwen/Qwen2.5-7B-Instruct-GGUF/resolve/bb5d59e06d9551d752d08b292a50eb208b07ab1f"
QWEN_05B = "Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67"
MODELS = (
    (QWEN_7B, ANCHOR, "dfce12e3862a5283ccfb88221b48480e58745165de856439950d0f22590580db"),
    (QWEN_7B, "qwen2.5-7b-instruct-q4_k_m-00002-of-00002.gguf",
     "539cf93f78e887edea1c04e2d7d8cdaca9d01dae9c9025bcb8accbe29df3d72a"),
    (QWEN_05B, CANDIDATE, "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"),
)
RESERVE_MIB = 1024
INSUFFICIENT = "Insufficient free VRAM for this model and context"

# Run this in a CUDA engine container so the fixture consumes real VRAM.
ALLOCATE = """import ctypes as C
import sys
import time

cuda = C.CDLL('libcuda.so.1')

def check(name, *args):
    status = getattr(cuda, name)(*args)
    if status:
        raise RuntimeError(f'{name}: CUDA error {status}')

check('cuInit', 0)
device = C.c_int()
check('cuDeviceGet', C.byref(device), 0)
context = C.c_void_p()
check('cuDevicePrimaryCtxRetain', C.byref(context), device)
check('cuCtxSetCurrent', context)
free, total = C.c_size_t(), C.c_size_t()
check('cuMemGetInfo_v2', C.byref(free), C.byref(total))
size = free.value - int(sys.argv[1]) * 1024**2
if size <= 0:
    raise RuntimeError('Insufficient idle GPU memory to set the test budget')
ptr = C.c_uint64()
check('cuMemAlloc_v2', C.byref(ptr), C.c_size_t(size))
check('cuMemsetD8_v2', ptr, 0, C.c_size_t(size))
check('cuCtxSynchronize')
print('allocated', flush=True)
time.sleep(300)
"""


def command(*args):
    return subprocess.check_output(args, text=True, timeout=75).strip()


def docker(*args):
    return command("docker", *args)


def wait_until(description, check):
    deadline = time.monotonic() + 25
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(0.25)
    raise AssertionError(f"timed out waiting for {description}")


def verify_checksum(path, expected):
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for chunk in iter(lambda: source.read(1024**2), b""):
            digest.update(chunk)
    if digest.hexdigest() != expected:
        raise ValueError(f"SHA-256 mismatch for {path}")


def download_models(directory):
    directory.mkdir(parents=True, exist_ok=True)

    def fetch(model):
        base, filename, checksum = model
        target = directory / filename
        if target.exists():
            verify_checksum(target, checksum)
            return
        with tempfile.TemporaryDirectory(dir=directory) as temp:
            pending = Path(temp) / filename
            subprocess.run(["curl", "-fsSL", "--retry", "3", "-o", pending, f"https://huggingface.co/{base}/{filename}"],
                           check=True, timeout=900)
            verify_checksum(pending, checksum)
            pending.chmod(0o644)
            pending.replace(target)

    with ThreadPoolExecutor(len(MODELS)) as pool:
        list(pool.map(fetch, MODELS))


def query_gpu(selector):
    output = command("nvidia-smi", "-i", selector, "--query-gpu=uuid,pci.bus_id,memory.free,memory.used",
                     "--format=csv,noheader,nounits")
    uuid, bus, free, used = (value.strip() for value in output.split(","))
    domain, address = bus.lower().split(":", 1)
    return uuid, f"pci:{int(domain, 16):04x}:{address}", int(free), int(used)


def idle_gpu(selector):
    uuid, pci, free, used = query_gpu(selector)
    assert used == 0 and free >= 9000, (
        f"Expected an idle NVIDIA GPU with at least 9000 MiB free, got {free} MiB free and {used} MiB used on {pci}"
    )
    return uuid, pci, free


def containers(router, role=None):
    filters = ["--filter", f"label=io.fancylm.router={router}"]
    if role:
        filters.extend(["--filter", f"label=io.fancylm.role={role}"])
    return docker("ps", "-aq", *filters).splitlines()


def remove(container):
    result = subprocess.run(["docker", "rm", "-f", container], capture_output=True, text=True, timeout=30)
    if result.returncode and "No such container" not in result.stderr:
        raise RuntimeError(f"Could not remove container {container}: {result.stderr.strip()}")


@contextmanager
def running_container(*args):
    name = f"fancylm-capacity-{uuid4().hex}"
    try:
        container = docker("create", "--name", name, "--pull=never", "--network", "none", *args)
        docker("start", container)
        yield container
    except Exception:
        subprocess.run(["docker", "logs", "--tail", "40", name], timeout=15)
        raise
    finally:
        remove(name)


def model(engine, file, context, batch, extra_env=()):
    return {"placement": {"engine": engine, "executable": "/app/llama-server", "context": context,
                          "path": f"/models/{file}"},
            "env": [f"LLAMA_ARG_BATCH={batch}", f"LLAMA_ARG_UBATCH={batch}", *extra_env]}


@contextmanager
def router(image, fixture, name, gpu, models, engines):
    config = fixture / f"{name}.yaml"
    config.write_text(json.dumps({"globalTTL": 0, "gpuPlacement": {"reserveMiB": RESERVE_MIB, "waitSeconds": 8},
                                  "models": models, "engines": engines}))
    config.chmod(0o644)
    sock = Path("/var/run/docker.sock")
    container = None
    try:
        with running_container("--gpus", gpu, "-e", "NVIDIA_DRIVER_CAPABILITIES=utility",
                               "--group-add", str(sock.stat().st_gid), "-v", f"{sock}:{sock}",
                               "-v", f"{config}:/etc/fancylm/config/config.yaml:ro", image) as container:
            docker("exec", container, "curl", "-fsS", "--retry", "10", "--retry-connrefused",
                   "http://localhost:8080/health")
            yield container
    finally:
        if container:
            for child in containers(container):
                remove(child)


def api(router_id, path, body=None, method="GET"):
    args = ["-H", "Content-Type: application/json", "--data-binary", json.dumps(body)] if body is not None else []
    reply = docker("exec", router_id, "curl", "-sS", "--max-time", "60", "-w", "\n%{http_code}",
                   "-X", method, *args, "http://localhost:8080" + path)
    payload, _, status = reply.rpartition("\n")
    return int(status), json.loads(payload) if payload.startswith("{") else payload


def placement(router_id):
    status, payload = api(router_id, "/api/placement")
    assert status == 200, payload
    return payload


def completion(router_id, name, tokens=8):
    return api(router_id, "/v1/completions", {"model": name, "prompt": "Name the primary colors:",
                                             "temperature": 0, "max_tokens": tokens, "ignore_eos": tokens > 8}, "POST")


def complete(router_id, name, tokens=8):
    status, response = completion(router_id, name, tokens)
    assert status == 200 and response["usage"]["completion_tokens"] > 0, (name, status, response)


def complete_together(resident, test):
    start = Barrier(2, timeout=10)

    def request(router_id, name):
        start.wait()
        complete(router_id, name, tokens=256)

    def active(router_id, name):
        return placement(router_id)["models"][name]["active"] > 0

    def overlapping():
        # Each router receives one request, so two active anchor samples
        # prove it was still running when the candidate was sampled.
        return active(resident, "anchor") and active(test, "candidate") and active(resident, "anchor")

    with ThreadPoolExecutor(2) as pool:
        anchor = pool.submit(request, resident, "anchor")
        candidate = pool.submit(request, test, "candidate")
        wait_until("both models to have active requests", overlapping)
        anchor.result()
        candidate.result()


def expect_queue(router_id, name):
    waiting = ""
    with ThreadPoolExecutor(1) as pool:
        request = pool.submit(completion, router_id, name)
        while not request.done():
            reason = placement(router_id)["models"][name].get("waiting", "")
            if INSUFFICIENT in reason:
                waiting = reason
            assert not containers(router_id, "worker"), f"{name} launched while queued"
            time.sleep(0.25)
        status, response = request.result()
    assert status == 503 and waiting and not containers(router_id, "worker"), (name, status, response, waiting)
    print(f"{name} queued for VRAM and returned HTTP 503", flush=True)


@contextmanager
def budget(router_id, stock, gpu, uuid, pci, target):
    with running_container("--gpus", gpu, "--entrypoint", "python3", stock, "-c", ALLOCATE, str(target)) as pad:
        wait_until("CUDA pressure allocation", lambda: "allocated" in docker("logs", pad))
        free = query_gpu(uuid)[2]
        assert abs(free - target) <= 64, f"Expected about {target} MiB free, found {free} MiB"

        def sampled():
            state = placement(router_id)
            assert not state["simulated"], state
            return any(c["id"] == pci and not c["stale"] and abs(c["freeMiB"] - free) <= 16
                       for c in state["cards"])

        wait_until(f"router to report {free} MiB free on {pci}", sampled)
        print(f"{free} MiB free on {pci} with {RESERVE_MIB} MiB reserved", flush=True)
        yield free


def exercise(image, stock, patched, fixture, models, selector):
    uuid, pci, idle = idle_gpu(selector)
    gpu = f"device={uuid}"
    config = fixture / "llama.cpp"
    config.mkdir()
    (config / "config.ini").write_text("spec-type = ngram-simple\nspec-ngram-simple-size-m = 64\n")
    mounts = [f"{models}:/models:ro", f"{config}:/speculative/llama.cpp:ro"]
    engines = {name: {"type": "llama.cpp", "image": engine_image, "volumes": mounts, "gpus": gpu}
               for name, engine_image in (("stock-cuda", stock), ("patched-cuda", patched))}
    anchor = {"anchor": model("stock-cuda", ANCHOR, 32768, 512)}
    candidates = {
        "stock": model("stock-cuda", CANDIDATE, 4096, 1024),
        "speculative": model("patched-cuda", CANDIDATE, 4096, 1024, ("XDG_CONFIG_HOME=/speculative",)),
        "candidate": model("patched-cuda", CANDIDATE, 4096, 1024),
    }
    # Give the resident worker its own router so it cannot be evicted for a candidate.
    with router(image, fixture, "anchor", gpu, anchor, engines) as resident:
        complete(resident, "anchor")
        resident_worker, = containers(resident, "worker")
        anchor_state = placement(resident)["models"]["anchor"]
        assert anchor_state["startupVramMiB"][pci] > 0, anchor_state
        with router(image, fixture, "candidates", gpu, candidates, engines) as test:
            with budget(test, stock, gpu, uuid, pci, 1800) as free:
                expect_queue(test, "stock")
                expect_queue(test, "speculative")
                complete(test, "candidate")
                candidate, = containers(test, "worker")
                state = placement(test)["models"]["candidate"]
                estimate = state["cards"][pci]
                measured = state["startupVramMiB"][pci]
                assert 0 < estimate <= free - RESERVE_MIB and 0 < measured <= free - RESERVE_MIB, state
                print(f"candidate estimated {estimate} MiB, measured {measured} MiB at startup", flush=True)
                complete_together(resident, test)
                assert containers(resident, "worker") == [resident_worker]
                assert containers(test, "worker") == [candidate]
                status, response = api(test, "/api/models/unload/candidate", method="POST")
                assert status == 200, response
                wait_until("candidate unload", lambda: not containers(test, "worker"))
            with budget(test, stock, gpu, uuid, pci, 1450):
                expect_queue(test, "candidate")
                complete(resident, "anchor")
                assert containers(resident, "worker") == [resident_worker]
    wait_until("GPU memory to return to idle", lambda: query_gpu(uuid)[2] >= idle - 16)
    print("PASS: stock and speculative fallback, concurrent CUDA inference, low-memory queue and cleanup")


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    signal.signal(signal.SIGHUP, signal.default_int_handler)
    images = sys.argv[1:]
    docker("image", "inspect", "--format={{.Id}}", *images)
    uuid, _, _ = idle_gpu(os.environ.get("CUDA_TEST_GPU", "0"))
    with tempfile.TemporaryDirectory(prefix="fancylm-cuda-capacity-") as temp:
        fixture = Path(temp)
        models = Path(os.environ.get("CUDA_CAPACITY_MODELS", fixture / "models")).resolve()
        download_models(models)
        exercise(*images, fixture, models, uuid)
