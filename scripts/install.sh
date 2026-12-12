#!/bin/sh
# This script installs FancyLM on Linux.
# Pass a locally built Linux binary, or omit it to install the latest published release.

set -eu

FANCYLM_DEFAULT_ADDRESS=${FANCYLM_DEFAULT_ADDRESS:-"127.0.0.1:8080"}

red="$( (/usr/bin/tput bold || :; /usr/bin/tput setaf 1 || :) 2>&-)"
plain="$( (/usr/bin/tput sgr0 || :) 2>&-)"

status() { echo ">>> $*" >&2; }
error() { echo "${red}ERROR:${plain} $*"; exit 1; }
warning() { echo "${red}WARNING:${plain} $*"; }

available() { command -v "$1" >/dev/null; }
require() {
    _MISSING=''
    for TOOL in "$@"; do
        if ! available "$TOOL"; then
            _MISSING="$_MISSING $TOOL"
        fi
    done

    echo "$_MISSING"
}

SUDO=
if [ "$(id -u)" -ne 0 ]; then
    if ! available sudo; then
        error "This script requires superuser permissions. Please re-run as root."
    fi

    SUDO="sudo"
fi

NEEDS=$(require tee install)
if [ -n "$NEEDS" ]; then
    status "ERROR: The following tools are required but missing:"
    for NEED in $NEEDS; do
        echo "  - $NEED"
    done
    exit 1
fi

[ "$(uname -s)" = "Linux" ] || error 'This script is intended to run on Linux only.'

ARCH=$(uname -m)
case "$ARCH" in
    x86_64) ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
    *) error "Unsupported architecture: $ARCH" ;;
esac

IS_WSL2=false

KERN=$(uname -r)
case "$KERN" in
    *icrosoft*WSL2 | *icrosoft*wsl2) IS_WSL2=true;;
    *icrosoft) error "Microsoft WSL1 is not currently supported. Please use WSL2 with 'wsl --set-version <distro> 2'" ;;
    *) ;;
esac

download_binary() {
    for tool in tar python3 mktemp; do
        available "$tool" || error "Downloading a release requires $tool."
    done

    TMPDIR=$(mktemp -d)
    trap 'rm -rf "${TMPDIR}"' EXIT INT TERM HUP
    python3 - "$ARCH" "$TMPDIR/fancylm.tar.gz" <<'PYTHON'
import json
import sys
import urllib.error
import urllib.request

arch, destination = sys.argv[1:]
try:
    with urllib.request.urlopen("https://api.github.com/repos/TheFancyRobot/FancyLM/releases/latest") as response:
        release = json.load(response)
except urllib.error.HTTPError as exc:
    if exc.code == 404:
        sys.exit("No FancyLM release is available. Run make native and pass its binary to install.sh.")
    raise

name = f"fancylm_{release['tag_name'].lstrip('v')}_linux_{arch}.tar.gz"
for asset in release.get("assets", []):
    if asset["name"] == name:
        print("Downloading:", asset["browser_download_url"], file=sys.stderr)
        urllib.request.urlretrieve(asset["browser_download_url"], destination)
        break
else:
    sys.exit(f"Release archive {name} is missing.")
PYTHON

    status "Extracting to /usr/local/bin"
    tar -xzf "$TMPDIR/fancylm.tar.gz" -C "$TMPDIR" fancylm
    $SUDO install -m 0755 "$TMPDIR/fancylm" /usr/local/bin/fancylm
}
case $# in
    0) download_binary ;;
    1) [ -f "$1" ] && [ -x "$1" ] || error "Expected an executable FancyLM binary at $1."
       $SUDO install -m 0755 "$1" /usr/local/bin/fancylm ;;
    *) error "Usage: install.sh [path/to/fancylm]" ;;
esac

configure_files() {
    $SUDO install -d -m 0755 /etc/fancylm
    if [ ! -f "/etc/fancylm/config.yaml" ]; then
        status "Creating default config.yaml..."
        cat <<EOF | $SUDO tee /etc/fancylm/config.yaml >/dev/null
# default 15s likely to fail for default models due to downloading models
healthCheckTimeout: 60

models:
  "qwen2.5":
    cmd: |
      docker run
        --rm
        -p \${PORT}:8080
        --name qwen2.5
      ghcr.io/ggml-org/llama.cpp:server
        -hf bartowski/Qwen2.5-0.5B-Instruct-GGUF:Q4_K_M
    cmdStop: docker stop qwen2.5

  "smollm2":
    cmd: |
      docker run
        --rm
        -p \${PORT}:8080
        --name smollm2
      ghcr.io/ggml-org/llama.cpp:server
        -hf bartowski/SmolLM2-135M-Instruct-GGUF:Q4_K_M
    cmdStop: docker stop smollm2
EOF
    fi
}

configure_systemd() {
    if ! id fancylm >/dev/null 2>&1; then
        status "Creating fancylm user..."
        $SUDO useradd -r -s /bin/false -U -m -d /var/lib/fancylm fancylm
    fi
    if getent group render >/dev/null 2>&1; then
        status "Adding fancylm user to render group..."
        $SUDO usermod -a -G render fancylm
    fi
    if getent group video >/dev/null 2>&1; then
        status "Adding fancylm user to video group..."
        $SUDO usermod -a -G video fancylm
    fi
    if getent group docker >/dev/null 2>&1; then
        status "Adding fancylm user to docker group..."
        $SUDO usermod -a -G docker fancylm
    fi

    status "Adding current user to fancylm group..."
    $SUDO usermod -a -G fancylm "$(whoami)"

    status "Creating fancylm systemd service..."
    cat <<EOF | $SUDO tee /etc/systemd/system/fancylm.service >/dev/null
[Unit]
Description=FancyLM
After=network.target

[Service]
User=fancylm
Group=fancylm

# set this to match your environment
ExecStart=/usr/local/bin/fancylm --config /etc/fancylm/config.yaml --watch-config -listen ${FANCYLM_DEFAULT_ADDRESS}

Restart=on-failure
RestartSec=3
StartLimitBurst=3
StartLimitInterval=30

[Install]
WantedBy=multi-user.target
EOF
    SYSTEMCTL_RUNNING="$(systemctl is-system-running || true)"
    case $SYSTEMCTL_RUNNING in
        running|degraded)
            status "Enabling and starting fancylm service..."
            $SUDO systemctl daemon-reload
            $SUDO systemctl enable fancylm

            $SUDO systemctl restart fancylm
            status "The FancyLM API is now available at http://${FANCYLM_DEFAULT_ADDRESS}"
            ;;
        *)
            warning "systemd is not running"
            if [ "$IS_WSL2" = true ]; then
                warning "see https://learn.microsoft.com/en-us/windows/wsl/systemd#how-to-enable-systemd to enable it"
            fi
            ;;
    esac
}

configure_files
if available systemctl; then
    configure_systemd
fi

# WSL2 only supports GPUs via nvidia passthrough
# so check for nvidia-smi to determine if GPU is available
if [ "$IS_WSL2" = true ]; then
    if available nvidia-smi && [ -n "$(nvidia-smi | grep -o "CUDA Version: [0-9]*\.[0-9]*")" ]; then
        status "Nvidia GPU detected."
    fi
    exit 0
fi

status 'Customize the config file at /etc/fancylm/config.yaml.'
status 'Install complete.'
