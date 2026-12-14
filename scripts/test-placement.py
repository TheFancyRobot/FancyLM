"""CPU-only lifecycle test. Run after make demo-build, from any directory."""
from concurrent.futures import ThreadPoolExecutor
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import shlex
import socket
import subprocess
import tempfile
import threading
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

ROOT = Path(__file__).resolve().parents[1]


def ports(count):
    # Verify the entire worker range is available before launching the fork.
    while True:
        sockets = []
        try:
            for i in range(count):
                sock = socket.socket()
                sockets.append(sock)
                sock.bind(("127.0.0.1", start + i if i else 0))
                if i == 0:
                    start = sock.getsockname()[1]
                    if start + count > 65535:
                        break
            else:
                return start
        except OSError:
            pass
        finally:
            for sock in sockets:
                sock.close()


def wait_for(check, timeout=12):
    until = time.monotonic() + timeout
    while time.monotonic() < until:
        try:
            result = check()
            if result:
                return result
        except (OSError, URLError):
            pass
        time.sleep(0.07)
    raise AssertionError(f"timed out waiting for {check}")


def exercise(directory):
    port = ports(7)
    base = f"http://127.0.0.1:{port}"
    config = directory / "config.yaml"
    worker = directory / "worker"
    worker.write_text("#!/bin/sh\nexec " + shlex.quote(str(ROOT / "build/fake-model")) + ' -tokens 24 -tps 6 "$@"\n')
    worker.chmod(0o700)
    models = {"a": 5000, "b": 5000, "wide": 13000, "huge": 18000}
    settings = {
        "startPort": port + 1,
        "globalTTL": 25,
        "store": {"path": str(directory / "demo.sqlite")},
        "gpuPlacement": {"simulatedGPUs": [8192, 8192], "reserveMiB": 512, "waitSeconds": 7},
        "models": {name: {"placement": {"engine": "simulated", "simulatedMiB": size, "executable": str(worker)}} for name, size in models.items()},
    }
    settings["models"]["wide"]["ttl"] = 2
    settings["models"]["broken"] = {"placement": {"engine": "simulated", "simulatedMiB": 500, "executable": str(directory / "missing-worker")}}
    config.write_text(json.dumps(settings))

    def request(path, data=None, method=None):
        body = None if data is None else json.dumps(data).encode()
        with urlopen(Request(base + path, data=body, method=method, headers={"Content-Type": "application/json"}), timeout=20) as r:
            return r.read()

    def status():
        return json.loads(request("/api/placement"))

    def load(model):
        return request("/upstream/" + model + "/health")

    def ttl(model, seconds):
        return request("/api/models/idle-timeout/" + model, {"seconds": seconds}, "PUT")

    def run():
        return subprocess.Popen([str(ROOT / "build/fancylm"), "-config", str(config), "-listen", f"127.0.0.1:{port}"],
                                cwd=ROOT, stdout=log, stderr=subprocess.STDOUT)

    def stop(proc):
        proc.terminate()
        proc.wait(12)

    with (directory / "router.log").open("w+") as log:
        proc = run()
        try:
            assert wait_for(status)["simulated"]
            ttl("wide", 0)
            with ThreadPoolExecutor(3) as pool:
                list(pool.map(load, ["a", "b"]))
                snap = status()
                assert sorted(c["freeMiB"] for c in snap["cards"]) == [3192, 3192], snap
                assert snap["models"]["a"]["cards"].keys() != snap["models"]["b"]["cards"].keys()
                stream = pool.submit(request, "/v1/chat/completions", {
                    "model": "a", "stream": True, "messages": [{"role": "user", "content": "hello"}]})
                wait_for(lambda: status()["models"]["a"]["active"] == 1)
                ttl("a", 1)
                wide = pool.submit(load, "wide")
                time.sleep(2)
                snap = status()
                assert snap["models"]["a"]["active"] == 1 and snap["models"]["wide"]["waiting"], snap
                assert b"[DONE]" in stream.result()
                wide.result()
            snap = status()
            assert len(snap["models"]["wide"]["cards"]) == 2 and snap["models"]["a"]["state"] == "stopped", snap
            time.sleep(3.2)  # Cross the configured TTL and at least one eviction tick.
            wide_status = status()["models"]["wide"]
            assert wide_status["state"] == "ready" and wide_status["seconds"] == 0 and "expiresAt" not in wide_status, wide_status
            assert next(m for m in json.loads(request("/running"))["running"] if m["model"] == "wide")["ttl"] == 0
            ttl("wide", 1)
            wait_for(lambda: status()["models"]["wide"]["state"] == "stopped")
            assert all(c["freeMiB"] == 8192 for c in status()["cards"])
            try:
                load("broken")
                raise AssertionError("missing executable started")
            except HTTPError as exc:
                assert exc.code >= 500
            snap = status()
            assert not snap["models"]["broken"].get("cards")
            assert all(c["freeMiB"] == 8192 for c in snap["cards"])
            for value in (-1, 1.2):
                try:
                    ttl("a", value)
                    raise AssertionError(f"accepted invalid timeout {value}")
                except HTTPError as exc:
                    assert exc.code == 400
            # Abandon an unplaceable cold start and watch its reservation disappear.
            conn = http.client.HTTPConnection("127.0.0.1", port)
            conn.request("GET", "/upstream/huge/health")
            wait_for(lambda: status()["models"]["huge"]["waiting"])
            conn.close()
            wait_for(lambda: not status()["models"]["huge"].get("waiting"), 4)
            try:
                load("huge")
                raise AssertionError("oversized model loaded")
            except HTTPError as exc:
                assert exc.code == 503, (exc.code, exc.read())
            stop(proc)
            proc = run()
            snap = wait_for(status)
            assert snap["models"]["a"]["seconds"] == 1 and snap["models"]["a"]["source"] == "override", snap
            ttl("a", None)
            assert status()["models"]["a"]["seconds"] == 25
            request("/api/settings/idle-timeout", {"seconds": 1}, "PUT")
            load("a")
            wait_for(lambda: status()["models"]["a"]["state"] == "stopped")
            assert all(c["freeMiB"] == 8192 for c in status()["cards"])
            print("PASS: concurrent admission, multi-GPU placement, active-stream protection, pressure eviction, idle unload, startup rollback, cancellation, 503, durable timeout and reset")
        except BaseException:
            log.flush()
            print((directory / "router.log").read_text()[-10000:])
            raise
        finally:
            if proc.poll() is None:
                stop(proc)


def exercise_whole_workers(directory):
    """A three-card resident, a smaller neighbor and a queued replacement."""
    port = ports(7)
    base = f"http://127.0.0.1:{port}"
    config = directory / "whole-workers.yaml"
    worker = directory / "worker"
    sizes = {"large": 22000, "small": 6400, "incoming": 6000, "impossible": 33000}
    config.write_text(json.dumps({
        "startPort": port + 1,
        "store": {"path": str(directory / "whole-workers.sqlite")},
        "gpuPlacement": {"simulatedGPUs": [8192] * 4, "reserveMiB": 512, "waitSeconds": 12},
        "models": {name: {"placement": {"engine": "simulated", "simulatedMiB": size,
                                       "executable": str(worker)}} for name, size in sizes.items()},
    }))

    def status():
        return json.loads(urlopen(base + "/api/placement", timeout=3).read())["models"]

    def load(name):
        with urlopen(base + "/upstream/" + name + "/health", timeout=15) as response:
            return response.read()

    def stream(name):
        body = json.dumps({"model": name, "stream": True, "messages": [{"role": "user", "content": "hi"}]}).encode()
        req = Request(base + "/v1/chat/completions", body, {"Content-Type": "application/json"})
        with urlopen(req, timeout=15) as response:
            return response.read()

    with (directory / "whole.log").open("w+") as log:
        proc = subprocess.Popen([str(ROOT / "build/fancylm"), "-config", str(config), "-listen",
                                 f"127.0.0.1:{port}"], stdout=log, stderr=subprocess.STDOUT)
        blocked = http.client.HTTPConnection("127.0.0.1", port)
        try:
            wait_for(status)
            load("large")
            original = status()["large"]["cards"]
            assert len(original) == 3
            load("small")
            # An older, impossible request must not block a feasible cold start.
            blocked.request("GET", "/upstream/impossible/health")
            wait_for(lambda: status()["impossible"].get("waiting"))
            load("incoming")
            snap = status()
            assert snap["small"]["state"] == "stopped" and snap["large"]["cards"] == original, snap
            blocked.close()
            wait_for(lambda: not status()["impossible"].get("waiting"))

            with ThreadPoolExecutor(4) as pool:
                first = pool.submit(stream, "incoming")
                wait_for(lambda: status()["incoming"]["active"] == 1)
                second = pool.submit(stream, "large")
                wait_for(lambda: status()["large"]["active"] == 1)
                pending = [pool.submit(load, "small") for _ in range(2)]
                wait_for(lambda: status()["small"].get("waiting"))
                assert not any(f.done() for f in pending)
                assert b"[DONE]" in first.result()
                assert b"[DONE]" in second.result()
                for f in pending:
                    f.result()
            snap = status()
            assert snap["large"]["cards"] == original and snap["incoming"]["state"] == "stopped", snap
            assert snap["small"]["state"] == "ready", snap
            print("PASS: smallest whole worker, blocked queue backfill, cancellation, active streams and shared startup")
        finally:
            blocked.close()
            proc.terminate()
            proc.wait(12)


def exercise_shared_gpu(directory):
    """An owner declines a stale eviction. Connected callers survive until a new memory sample."""
    port = ports(2)
    used = directory / "used"
    used.write_text(str(800 * 1024**2))
    refused, may_stop, stopped = threading.Event(), threading.Event(), threading.Event()

    class Owner(BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b'[{"model":"instance","needs":{"pci:0000:03:00.0":800}}]')

        def do_POST(self):
            payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            assert payload == {"evict": "instance"}
            permitted = may_stop.is_set()
            (stopped if permitted else refused).set()
            self.send_response(200)
            self.end_headers()
            self.wfile.write(json.dumps(permitted).encode())

        def log_message(self, *args):
            pass

    def executable(name, script):
        path = directory / name
        path.write_text(script)
        path.chmod(0o700)
        return str(path)

    monitor = executable("read-memory", f"""#!/bin/sh
echo 'device,PCI Bus,VRAM Total Used Memory (B),VRAM Total Memory (B)'
echo "card0,0000:03:00.0,$(cat {shlex.quote(str(used))}),1073741824"
""")
    fitter = executable("fit", "#!/bin/sh\necho 'GPU0 500 60 30'\n")
    worker = executable("serve", f"""#!/usr/bin/env python3
import os, sys
binary = {str(ROOT / "build/fake-model")!r}
os.execl(binary, binary, '-listen', '127.0.0.1:' + sys.argv[sys.argv.index('--port')+1], '-tokens', '4', '-tps', '8')
""")
    with ThreadingHTTPServer(("127.0.0.1", 0), Owner) as owner:
        threading.Thread(target=owner.serve_forever, daemon=True).start()
        cfg = {"startPort": port + 1, "gpuPlacement": {
            "idleWorkerURL": f"http://127.0.0.1:{owner.server_port}/idle-workers", "waitSeconds": 0,
            "reserveMiB": 32, "devices": {"llama.cpp": {"pci:0000:03:00.0": "GPU0"}}},
            "store": {"path": str(directory / "shared.sqlite")},
            "performance": {"every": "5s", "monitors": [{"use": "rocm-smi", "settings": {"path": monitor}}]},
            "models": {"chat": {"concurrencyLimit": 1, "placement": {
                "engine": "llama.cpp", "path": "/fixture.gguf", "fitExecutable": fitter, "executable": worker}}}}
        path = directory / "shared.yaml"
        path.write_text(json.dumps(cfg))
        base = f"http://127.0.0.1:{port}"
        with (directory / "shared.log").open("w+") as log:
            proc = subprocess.Popen([str(ROOT / "build/fancylm"), "-config", str(path), "-listen",
                                     f"127.0.0.1:{port}"], stdout=log, stderr=subprocess.STDOUT)
            try:
                wait_for(lambda: urlopen(base + "/health", timeout=1).close() or True)
                def chat():
                    body = json.dumps({"model": "chat", "messages": [{"role": "user", "content": "hi"}]}).encode()
                    with urlopen(Request(base + "/v1/chat/completions", body,
                                         {"Content-Type": "application/json"}), timeout=25) as r:
                        return json.load(r)["choices"]
                with ThreadPoolExecutor(3) as pool:
                    requests = [pool.submit(chat) for _ in range(3)]
                    assert refused.wait(10)
                    assert not any(r.done() for r in requests)
                    may_stop.set()
                    assert stopped.wait(5)
                    assert not any(r.done() for r in requests)
                    used.write_text("0")
                    assert all(r.result() for r in requests)
                print("PASS: conditional external eviction, fresh GPU readings, three queued completions at concurrency one")
            except BaseException:
                log.flush()
                print((directory / "shared.log").read_text()[-4000:])
                raise
            finally:
                proc.terminate()
                proc.wait(10)
                owner.shutdown()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="fancylm-test-") as tmp:
        exercise(Path(tmp))
        exercise_whole_workers(Path(tmp))
        exercise_shared_gpu(Path(tmp))
