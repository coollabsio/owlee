#!/usr/bin/env bash
# Prints the Owlee version: `const Version` in internal/platform/version.go.
# `--stdin` prints the version of the version.go on standard input.
# With a version (for example `0.2.0`), sets it in internal/platform/version.go and apps/web/package.json.
# `scripts/release.sh` sets the version of a release; see RELEASE.md.
set -euo pipefail
cd "$(dirname "$0")/.."

file=internal/platform/version.go

read_version() {
  sed -n 's/^const Version = "\([^"]*\)"$/\1/p' | head -n 1
}

current() {
  read_version < "$file"
}

if [ "${1:-}" = --stdin ]; then
  read_version
  exit 0
fi

if [ $# -eq 0 ]; then
  version=$(current)
  [ -n "$version" ] || { echo "no const Version in $file" >&2; exit 1; }
  echo "$version"
  exit 0
fi

new=$1
if ! [[ $new =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "'$new' is not a version such as 1.2.3 or 1.2.3-rc.1" >&2
  exit 1
fi
sed "s/^const Version = \"[^\"]*\"$/const Version = \"$new\"/" "$file" > "$file.tmp"
mv "$file.tmp" "$file"
# the first "version" of package.json is the package version
awk -v new="$new" '!done && /"version": "[^"]*"/ { sub(/"version": "[^"]*"/, "\"version\": \"" new "\""); done = 1 } { print }' \
  apps/web/package.json > apps/web/package.json.tmp
mv apps/web/package.json.tmp apps/web/package.json
echo "Owlee version: $(current)"
