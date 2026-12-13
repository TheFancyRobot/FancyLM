#!/usr/bin/env bash
# A new release note can share a number with a local upstream tag.
# Verify the module and release note in the tagged commit itself.
set -euo pipefail
cd "$(dirname "$0")/.."

highest=0
matches=()
for file in changelog/v*.md; do
    [[ $file =~ ^changelog/v([1-9][0-9]*)\.md$ ]] || continue
    number=${BASH_REMATCH[1]}
    tag="refs/tags/v$number"
    git cat-file -e "$tag:$file" 2>/dev/null || continue
    git show "$tag:go.mod" 2>/dev/null | grep -Fx 'module github.com/TheFancyRobot/FancyLM' >/dev/null || continue
    matches+=("--match=v$number")
    if (( number > highest )); then highest=$number; fi
done

case "${1:-}" in
    next) echo "v$((highest + 1))" ;;
    describe)
        if (( highest == 0 )); then matches=(--match=); fi
        git describe --tags --dirty --always "${matches[@]}"
        ;;
    *) echo 'Usage: release-version.sh next|describe' >&2; exit 2 ;;
esac
