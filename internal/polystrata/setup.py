"""Runs only in the disposable setup container. Workers mount /opt/strata read-only."""
import hashlib
import json
import re
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import urllib.request

ROOT = Path("/opt/strata")
TERMINAL = ROOT / "source/terminal"
TOOLS = TERMINAL / "tools"
MTP = ROOT / "mtp"
FRONTEND = "2bf0c4a90f829727d0f82d5ff5cb367d9da3ec96"
DRAFT_FILES = ("dense.bin", "dense.txt", "experts.bin", "draft_vocab.bin")
SHARD_SIZES = (10946624, 49859583136, 49376141504, 12087983520)


def stage(message):
    print("stage " + message, flush=True)


def run(*args):
    with subprocess.Popen([sys.executable, "-u", *args], cwd=ROOT, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True) as process:
        for line in process.stdout:
            progress = re.search(r"MTP draft layer:.*?[(]([0-9]+)%[)]", line)
            if progress:
                stage(f"Fetching Qwen MTP tensors · {progress[1]}%")
        if process.wait():
            raise RuntimeError(f"{Path(args[0]).name} failed")


def extract(url, digest, dest):
    with tempfile.TemporaryFile() as archive:
        with urllib.request.urlopen(url, timeout=120) as response:
            shutil.copyfileobj(response, archive)
        archive.seek(0)
        if hashlib.file_digest(archive, "sha256").hexdigest() != digest:
            raise ValueError("SHA-256 mismatch")
        archive.seek(0)
        with tarfile.open(fileobj=archive) as bundle:
            bundle.extractall(dest, filter="data")


def install(variant, digest):
    stage("Downloading and verifying the PolyStrata frontend")
    extract(f"https://codeload.github.com/simplexai-labs/PolyStrata/tar.gz/{FRONTEND}",
            "10864fd45d11e747dbf5bee108c3138aff77bbdf07d9f0d65d2bccec208a6655", ROOT)
    (ROOT / ("PolyStrata-" + FRONTEND)).rename(ROOT / "source")
    stage("Installing Python dependencies")
    run("-m", "pip", "install", "--only-binary=:all:", "--no-cache-dir",
        "--target", ROOT / "packages", "-r", TERMINAL / "requirements.txt")
    stage("Downloading and verifying the " + variant + " engine")
    extract("https://github.com/Niko1221/Strata/releases/download/v0.2.25/"
            f"strata-engine-0.1.73-linux-x86_64-{variant}.tar.gz", digest, ROOT / "engine")
    stage("Checking the runtime")
    run(TERMINAL / "serve/server.py", "--help")
    libs = subprocess.check_output(["ldd", ROOT / "engine/strata"], text=True)
    if "not found" in libs:
        raise RuntimeError("Missing shared libraries")
    if Path("/previous").is_dir():
        stage("Transferring prepared models")
        for name in ("models", "mtp", "weights"):
            source = Path("/previous") / name
            if source.is_dir():
                shutil.copytree(source, ROOT / name)
    (ROOT / "installed").write_text(variant)


def draft_ready(path):
    return all((path / f).is_file() and (path / f).stat().st_size for f in DRAFT_FILES)


def download(source):
    revision = "38bb39ee97821de2c9009abb7e93950eec396e66"
    url = f"https://huggingface.co/unsloth/Qwen3.8-Flash-Next-GGUF/resolve/{revision}/UD-Q4_K_XL/"
    hashes = ("4448186216b3af4cc558bbce2c3213f01608f8f8b2e5267a9767971dd3ec8082",
              "3f342f1c1580473f1ee94ddd5b28206e8c07a70fa1a366f59d1d6c922919a6c9",
              "56758f40269cad5cd9b0d3d6fbae0f40f6d5be6de49e4ab392dbe83157d9cbd3",
              "753bda48b98ba4f1636134a90a967de1b2d3908a236c026e464777342e53510a")
    source.parent.mkdir(exist_ok=True)
    for index, (path, digest) in enumerate(zip(shards(source), hashes), 1):
        if path.exists():
            continue
        stage(f"Downloading and verifying Qwen shard {index} of 4")
        sha = hashlib.sha256()
        tmp = path.with_suffix(".part")
        with urllib.request.urlopen(url + path.name, timeout=180) as response, tmp.open("wb") as out:
            length = int(response.headers.get("Content-Length", 0))
            percent = 0
            while block := response.read(4 << 20):
                sha.update(block)
                out.write(block)
                if length and out.tell() * 100 // length > percent:
                    percent = out.tell() * 100 // length
                    stage(f"Downloading Qwen shard {index} of 4 · {percent}%")
        if sha.hexdigest() != digest:
            tmp.unlink()
            raise ValueError("Shard checksum mismatch")
        tmp.rename(path)


def prepare(model, backend):
    source = Path(model["source"])
    if source.parent == ROOT / "weights":
        download(source)
    if valid_shards(source) != 4:
        raise ValueError("Expected all four Qwen UD-Q4_K_XL shards")
    dest = ROOT / "models" / model["key"]
    dest.parent.mkdir(exist_ok=True)
    work = ROOT / "preparing"
    # A canceled container may have left its unpublished conversion here.
    if work.exists():
        shutil.rmtree(work)
    work.mkdir()
    try:
        if not draft_ready(MTP):
            local = source.parent / "mtp/rt"
            if draft_ready(local):
                stage("Copying the local MTP pack")
                shutil.copytree(local, work / "rt")
            else:
                stage("Fetching and verifying Qwen MTP tensors")
                run(TOOLS / "mtp_fetch.py", "fetch", "--out", work)
                stage("Packing MTP tensors")
                gguf = work / "mtp.gguf"
                run(TOOLS / "mtp_pack.py", "--src", work, "--experts", "q2_0", "--out", gguf)
                run(TOOLS / "mtp_rt.py", "--gguf", gguf, "--out", work / "rt")
                shutil.copy(TERMINAL / "data/draft_vocab.bin", work / "rt")
            if not draft_ready(work / "rt"):
                raise ValueError("Incomplete MTP pack")
            (work / "rt").rename(MTP)
        stage("Packing the local GGUF and generating a run profile")
        run(TOOLS / "iq_pack.py", "--gguf", source, "--out", work / "pack", "--compat-bf16")
        if not all((work / "pack" / f).exists() for f in ("dense.bin", "native_experts.txt", "tokenizer", "index.txt")):
            raise ValueError("Incomplete GGUF pack")
        args = ["--pack", str(dest), "--native", str(source), "--resident-budget-gib", "40",
                "--expert-profile", str(TERMINAL / "data/expert-profile.bin"), "--expert-cache", "auto",
                "--prefill", "auto", "--spec", "4", "--spec-min-p", "0.5", "--mtp", str(MTP),
                "--max-context", "131072", "--vram-reserve-mib", "2304"]
        profile = dict(exe=str(ROOT / "engine/strata"), backend=backend, args=args, fancylm_managed=True, gpu_order="as_given",
                       cwd="/tmp", tokenizer=str(dest / "tokenizer"), log="/tmp/polystrata.log",
                       model_name=model["name"], drafting="mtp", env={"STRATA_ROUTE_TAIL_SKIP": "0"})
        (work / "pack/run.json").write_text(json.dumps(profile))
        (work / "pack").rename(dest)
    finally:
        shutil.rmtree(work, ignore_errors=True)


def shards(path):
    return [path.with_name(path.name.replace("00001-of-", f"{i:05d}-of-")) for i in range(1, 5)]


def valid_shards(source):
    return sum(p.is_file() and p.stat().st_size == size for p, size in zip(shards(source), SHARD_SIZES))


def main(request):
    action = request["action"]
    if action == "install":
        install(request["variant"], request["digest"])
        return
    if (ROOT / "installed").read_text() != request["variant"]:
        raise ValueError("Wrong runtime version")
    if action == "prepare":
        prepare(request["models"][0], request["variant"].split("-")[0])
    else:
        result = {}
        for model in request["models"]:
            source = Path(model["source"])
            result[model["key"]] = dict(shards=valid_shards(source),
                draft=draft_ready(MTP) or draft_ready(source.parent / "mtp/rt"),
                prepared=(ROOT / "models" / model["key"] / "run.json").is_file())
        print(json.dumps(result))


if __name__ == "__main__":
    main(json.load(sys.stdin))
