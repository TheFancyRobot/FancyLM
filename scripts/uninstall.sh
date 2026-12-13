#!/bin/sh
# This script uninstalls FancyLM on Linux.
# It removes the binary, systemd service, config.yaml (optional), and FancyLM user and group.

set -eu

red="$( (/usr/bin/tput bold || :; /usr/bin/tput setaf 1 || :) 2>&-)"
plain="$( (/usr/bin/tput sgr0 || :) 2>&-)"

status() { echo ">>> $*" >&2; }
error() { echo "${red}ERROR:${plain} $*"; exit 1; }
warning() { echo "${red}WARNING:${plain} $*"; }

available() { command -v "$1" >/dev/null; }

SUDO=
if [ "$(id -u)" -ne 0 ]; then
    if ! available sudo; then
        error "This script requires superuser permissions. Please re-run as root."
    fi

    SUDO="sudo"
fi

configure_systemd() {
    if [ -d /run/systemd/system ]; then
        status "Stopping fancylm service..."
        $SUDO systemctl stop fancylm
    fi

    status "Disabling fancylm service..."
    $SUDO systemctl disable fancylm
    $SUDO rm -f /etc/systemd/system/fancylm.service
    if [ -d /run/systemd/system ]; then
        $SUDO systemctl daemon-reload
    fi
}
if available systemctl && [ -f /etc/systemd/system/fancylm.service ]; then
    configure_systemd
fi

if [ -f /usr/local/bin/fancylm ]; then
    status "Removing fancylm binary..."
    $SUDO rm /usr/local/bin/fancylm
fi

if [ -f "/etc/fancylm/config.yaml" ]; then
    while true; do
        printf "Delete config.yaml (/etc/fancylm/config.yaml)? [y/N] " >&2
        read -r answer || answer=
        case "$answer" in
            [Yy]* ) 
                $SUDO rm /etc/fancylm/config.yaml
                $SUDO rmdir /etc/fancylm 2>/dev/null || true
                break
                ;;
            [Nn]* | "" ) 
                break
                ;;
            * ) 
                echo "Invalid input. Please enter y or n."
                ;;
        esac
    done
fi

if id fancylm >/dev/null 2>&1; then
    status "Removing fancylm user..."
    $SUDO userdel fancylm
fi

if getent group fancylm >/dev/null 2>&1; then
    status "Removing fancylm group..."
    $SUDO groupdel fancylm
fi
