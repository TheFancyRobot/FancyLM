"""Exercise sibling workers through the router API. Called by docker/test-integration.sh."""
from concurrent.futures import ThreadPoolExecutor
import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True, timeout=120).strip()


def wait_until(check):
    deadline = time.monotonic() + 20
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(0.2)
    raise AssertionError(f"timed out waiting for {check.__name__}")


def verify_worker_offload(worker, device, pci_id, backend):
    log = subprocess.check_output(["docker", "logs", worker], stderr=subprocess.STDOUT,
                                  text=True, timeout=10)
    assert re.fullmatch(rf"{backend}[0-9]+", device), device
    address = pci_id.removeprefix("pci:")
    assert any(f"using device {device} " in line and f"({address})" in line
               and (backend != "Vulkan" or "RADV " in line)
               for line in log.splitlines()), log
    assert re.search(r"offloaded [1-9][0-9]*/[0-9]+ layers to GPU", log), log


def cuda_worker_memory_mib(worker, pci_id):
    pids = set(docker("top", worker, "-eo", "pid").split()[1:])
    output = subprocess.check_output(
        ["nvidia-smi", "--id=" + pci_id.removeprefix("pci:"),
         "--query-compute-apps=pid,used_gpu_memory", "--format=csv,noheader,nounits"],
        text=True, timeout=10)
    rows = (line.split(",", 1) for line in output.splitlines() if line.strip())
    memory = sum(int(used) for pid, used in rows if pid.strip() in pids)
    assert memory > 0, f"No CUDA memory reported for worker PIDs {pids} on {pci_id}: {output}"
    return memory


def exercise(image, engine_image, model_file, mode):
    if mode not in ("simulated", "cuda-gpu", "rocm-gpu", "vulkan-gpu"):
        raise ValueError(f"unknown placement test mode: {mode}")
    hardware = mode != "simulated"
    with tempfile.TemporaryDirectory() as temp:
        fixture = Path(temp)
        # The CPU fixture runs real inference with simulated card capacities.
        script = fixture / "serve"
        script.write_text("""#!/bin/sh
set -eu
test "$WORKER_TEST" = "value with spaces"
port=${2##*:}
set -- /app/llama-server -m /models/stories.gguf --host 127.0.0.1 --port "$port" -ngl 0 -t 2 -c 256
if [ "${IGNORE_TERM:-}" = 1 ]; then
    trap '' TERM
    "$@" &
    wait
else
    exec "$@"
fi
""")
        script.chmod(0o755)
        spec = {"image": engine_image, "volumes": [f"{model_file}:/models/stories.gguf:ro"]}
        settings = {"waitSeconds": 60, "docker": {}}
        if hardware:
            if mode == "cuda-gpu":
                spec["gpus"] = "all"
            else:
                spec["devices"] = ["/dev/dri"] if mode == "vulkan-gpu" else ["/dev/kfd", "/dev/dri"]
            profile = {"engine": "llama.cpp", "path": "/models/stories.gguf",
                       "executable": "/app/llama-server", "context": 256}
        else:
            settings.update(simulatedGPUs=[8192, 8192], reserveMiB=512)
            spec["volumes"].append(f"{script}:/fixture/serve:ro")
            profile = {"engine": "simulated", "executable": "/fixture/serve", "simulatedMiB": 6000}
        settings["docker"][profile["engine"]] = spec
        models = {"stories": {"placement": profile, "env": ["WORKER_TEST=value with spaces"]}}
        if mode in ("cuda-gpu", "vulkan-gpu"):
            models["stories"]["env"].append("LLAMA_ARG_LOG_VERBOSITY=4")
        if mode == "vulkan-gpu":
            models["stories"]["env"].append("VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json")
        if not hardware:
            models["wide"] = {**models["stories"], "placement": {**profile, "simulatedMiB": 13000}}
            models["stubborn"] = {**models["stories"], "env": models["stories"]["env"] + ["IGNORE_TERM=1"]}
            models["broken"] = {"placement": {**profile, "executable": "/missing-test-worker"}}
        cfg = fixture / "config.yaml"
        cfg.write_text(json.dumps({"globalTTL": 0, "unloadTimeout": 2, "gpuPlacement": settings, "models": models}))
        cfg.chmod(0o644)
        sock = Path("/var/run/docker.sock")
        telemetry = ["--gpus", "all", "-e", "NVIDIA_DRIVER_CAPABILITIES=utility"] if mode == "cuda-gpu" else []
        router = docker("run", "-d", "--pull=never", "--network", "none", *telemetry,
                        "--group-add", str(sock.stat().st_gid), "-v", f"{sock}:{sock}",
                        "-v", f"{cfg}:/etc/fancylm/config/config.yaml:ro", image)
        label = f"label=io.fancylm.router={router}"

        def containers(role=None):
            filters = ["--filter", f"label=io.fancylm.role={role}"] if role else []
            return docker("ps", "-aq", "--filter", label, *filters).splitlines()

        def api(path, body=None, method=None):
            args = ["--data-binary", json.dumps(body), "-H", "Content-Type: application/json"] if body is not None else []
            if method:
                args.extend(["-X", method])
            return docker("exec", router, "curl", "-fsS", "--max-time", "100",
                          *args, "http://localhost:8080" + path)

        def complete(model):
            reply = json.loads(api("/v1/completions", {"model": model, "prompt": "Once upon a time",
                                                       "max_tokens": 4, "temperature": 0}))
            assert reply["usage"]["completion_tokens"] > 0 and reply["choices"][0]["text"]

        try:
            docker("exec", router, "curl", "-fsS", "--retry", "10", "--retry-connrefused", "http://localhost:8080/health")
            assert not containers()
            with ThreadPoolExecutor(2) as pool:
                list(pool.map(complete, ["stories", "stories"]))
            workers = containers("worker")
            assert len(workers) == 1 and not containers("probe"), workers
            initial = workers[0]
            state = json.loads(api("/api/placement"))
            assignment = state["models"]["stories"]["cards"]
            assert len(assignment) == 1 and all(v > 0 for v in assignment.values()), state
            if hardware:
                (pci_id, estimate), = assignment.items()
                assert not state["simulated"] and pci_id.startswith("pci:"), state
                args = json.loads(docker("inspect", "--format", "{{json .Args}}", initial))
                device = args[args.index("--device") + 1]
                print("Physical placement:", assignment, "engine device:", device)
                if mode == "cuda-gpu":
                    verify_worker_offload(initial, device, pci_id, "CUDA")
                    startup = state["models"]["stories"].get("startupVramMiB", {}).get(pci_id, 0)
                    assert startup > 0, state
                    memory = cuda_worker_memory_mib(initial, pci_id)
                    print(f"CUDA VRAM on {pci_id}: estimated {estimate} MiB, "
                          f"{startup} MiB at load, {memory} MiB after inference")
                elif mode == "vulkan-gpu":
                    verify_worker_offload(initial, device, pci_id, "Vulkan")
                current = "stories"
            else:
                complete("wide")
                assert initial not in containers()
                assert len(json.loads(api("/api/placement"))["models"]["wide"]["cards"]) == 2
                current = "wide"
            api("/api/models/idle-timeout/" + current, {"seconds": 1}, "PUT")
            wait_until(lambda: not containers())
            if not hardware:
                try:
                    complete("broken")
                except subprocess.CalledProcessError:
                    pass
                else:
                    raise AssertionError("missing worker executable unexpectedly served a request")
                assert not containers()
                complete("stubborn")
                api("/api/models/unload/stubborn", method="POST")
                wait_until(lambda: not containers())
            api("/api/models/idle-timeout/stories", {"seconds": 0}, "PUT")
            complete("stories")
            api("/api/models/unload/stories", method="POST")
            wait_until(lambda: not containers())
            complete("stories")
            docker("kill", router)
            wait_until(lambda: not containers())
            print("PASS: concurrent cold start, inference, placement, TTL, unload, restart and router crash cleanup")
        except BaseException:
            subprocess.run(["docker", "logs", "--tail", "50", router])
            raise
        finally:
            docker("rm", "-f", router)
            for container in containers():
                docker("rm", "-f", container)


if __name__ == "__main__":
    exercise(sys.argv[1], sys.argv[2], Path(sys.argv[3]).resolve(), sys.argv[4])
