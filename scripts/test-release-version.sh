#!/usr/bin/env bash
set -euo pipefail

repo=$(mktemp -d)
trap 'rm -rf -- "$repo"' EXIT
mkdir -p "$repo/scripts" "$repo/changelog/upstream"
cp "$(dirname "$0")/release-version.sh" "$repo/scripts/"
cp "$(dirname "$0")/../Makefile" "$repo/"
cd "$repo"
git init -q
git config user.name "FancyLM test"
git config user.email "test@example.invalid"
echo 'module example.org/upstream' > go.mod
touch changelog/v200.md
git add .
git commit -qm "Upstream release"
git tag v200
touch changelog/v279.md
git add .
git commit -qm "Last upstream release"
git tag v279

echo 'module github.com/TheFancyRobot/FancyLM' > go.mod
git mv changelog/v*.md changelog/upstream/
git commit -qam "Start FancyLM release history"
[[ $(scripts/release-version.sh describe) == "$(git rev-parse --short HEAD)" ]]
[[ $(scripts/release-version.sh next) == v1 ]]

echo '## v1 (Dec 13, 2026)' > changelog/v1.md
git add changelog/v1.md
git commit -qm "First FancyLM release"
[[ $(scripts/release-version.sh next) == v1 ]]
git tag v1
[[ $(scripts/release-version.sh describe) == v1 ]]
[[ $(scripts/release-version.sh next) == v2 ]]

touch changelog/v199.md
git add changelog/v199.md
git commit -qm "FancyLM v199"
git tag -a v199 -m "FancyLM v199"
touch changelog/v200.md
git add changelog/v200.md
git commit -qm "Prepare FancyLM v200"
[[ $(scripts/release-version.sh next) == v200 ]]
[[ $(scripts/release-version.sh describe) == v199-1-g* ]]
if output=$(make release 2>&1); then exit 1; fi
[[ $output == *"v200 already exists"* ]]
[[ $(git show v200:go.mod) == 'module example.org/upstream' ]]
