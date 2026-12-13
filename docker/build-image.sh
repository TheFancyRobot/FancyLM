#!/usr/bin/env bash
# Explicit engine options select a local unified build.
if [[ $# == 0 || ( $# == 1 && ( $1 == --push || $1 == --sd ) ) ]]; then
    exec "$(dirname "$0")/build-container.sh" "$@"
fi
export LLAMA_REF=${LLAMA_REF:-${LLAMA_COMMIT_HASH:-}}
export WHISPER_REF=${WHISPER_REF:-${WHISPER_COMMIT_HASH:-}}
export SD_REF=${SD_REF:-${SD_COMMIT_HASH:-}}
exec "$(dirname "$0")/unified/build-image.sh" "$@"
