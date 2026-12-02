#!/usr/bin/env bash
# Prints the Owlee version: `[workspace.package] version` in Cargo.toml.
# `--stdin` prints the version of the Cargo.toml on standard input.
# With a version (for example `0.2.0`), sets it in Cargo.toml, Cargo.lock and apps/web/package.json.
# `scripts/release.sh` sets the version of a release; see RELEASE.md.
set -euo pipefail
cd "$(dirname "$0")/.."

read_version() {
  awk '/^\[/{section=$0} section=="[workspace.package]" && /^version *=/{gsub(/[" ]/,"",$3); print $3; exit}'
}

current() {
  read_version < Cargo.toml
}

if [ "${1:-}" = --stdin ]; then
  read_version
  exit 0
fi

if [ $# -eq 0 ]; then
  version=$(current)
  [ -n "$version" ] || { echo "no [workspace.package] version in Cargo.toml" >&2; exit 1; }
  echo "$version"
  exit 0
fi

new=$1
if ! [[ $new =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "'$new' is not a version such as 1.2.3 or 1.2.3-rc.1" >&2
  exit 1
fi
awk -v new="$new" '/^\[/{section=$0} section=="[workspace.package]" && /^version *=/{$0="version = \"" new "\""} {print}' Cargo.toml > Cargo.toml.tmp
mv Cargo.toml.tmp Cargo.toml
cargo update --workspace --offline --quiet
# the first "version" of package.json is the package version
awk -v new="$new" '!done && /"version": "[^"]*"/ { sub(/"version": "[^"]*"/, "\"version\": \"" new "\""); done = 1 } { print }' \
  apps/web/package.json > apps/web/package.json.tmp
mv apps/web/package.json.tmp apps/web/package.json
echo "Owlee version: $(current)"
