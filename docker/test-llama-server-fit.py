"""Verify workload guards using the patched fitter and metadata-only GGUFs."""

import os
from pathlib import Path
import struct
import subprocess
import tempfile


def gguf_string(value):
    encoded = value.encode()
    return struct.pack("<Q", len(encoded)) + encoded


def check_fallback(root, model_metadata, config, expected):
    model = root / "model.gguf"
    metadata = b"GGUF" + struct.pack("<IQQ", 3, 0, len(model_metadata))
    for key, value in model_metadata.items():
        metadata += gguf_string(key) + struct.pack("<I", 8) + gguf_string(value)
    model.write_bytes(metadata + b"\0" * (-len(metadata) % 32))

    config_dir = root / "llama.cpp"
    config_dir.mkdir(exist_ok=True)
    (config_dir / "config.ini").write_text(config)
    result = subprocess.run(
        ["/app/llama", "fit-params", "-m", str(model), "-np", "1", "--fit-server-print"],
        env={**os.environ, "XDG_CONFIG_HOME": str(root)},
        capture_output=True, text=True, timeout=20,
    )
    if result.returncode != 2 or expected not in result.stderr:
        raise RuntimeError(f"Expected fallback ({expected}), got {result.returncode}: {result.stderr}")


with tempfile.TemporaryDirectory() as directory:
    root = Path(directory)
    qwen = {"general.architecture": "qwen2"}
    for config in ("embedding = true\n", "spec-type = ngram-simple\nspec-ngram-simple-size-m = 64\n"):
        check_fallback(root, qwen, config, "ordinary text completion settings")
    for decision in ("lfm3-d1", "lfm3-d1-omni"):
        check_fallback(root, {**qwen, "qwen2.decision.type": decision}, "", "without decision metadata")
