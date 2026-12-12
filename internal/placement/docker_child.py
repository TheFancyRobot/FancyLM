"""Tie the engine process to the router's Docker attach stream."""
import json
import os
import signal
import subprocess
import sys
import threading

stream = sys.stdin.buffer
frame = stream.readline()
if not frame:
    sys.exit(1)
request = json.loads(frame)


def watch_router():
    # docker run -i closes stdin on disconnect, including an abrupt router exit.
    # Exiting the child of docker-init tears down the whole container PID namespace.
    while os.read(0, 1):
        pass
    os._exit(1)


threading.Thread(target=watch_router, daemon=True).start()
env = os.environ.copy()
env.update(entry.split("=", 1) for entry in request["env"] or [])
child = subprocess.Popen(sys.argv[1:], stdin=subprocess.PIPE, env=env)
signal.signal(signal.SIGTERM, lambda sig, _: child.send_signal(sig))
signal.signal(signal.SIGINT, lambda sig, _: child.send_signal(sig))
child.communicate(request["input"].encode())
sys.exit(child.returncode if child.returncode >= 0 else 128 - child.returncode)
