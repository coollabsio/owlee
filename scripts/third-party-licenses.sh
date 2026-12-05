#!/usr/bin/env bash
# Writes THIRD_PARTY_LICENSES: the license texts of the Go modules compiled into the owlee binary (and of Go itself),
# and of the packages bundled into the web app, which are the `dependencies` of apps/web/package.json and the
# dependencies of those, not the devDependencies. Run it after `bun install` in apps/web, and before a release
# (see RELEASE.md). The output is sorted and has no date, so a second run without changed dependencies changes nothing.
set -euo pipefail
cd "$(dirname "$0")/.."

web=apps/web
[ -d "$web/node_modules" ] || { echo "$web/node_modules is missing: run bun install --frozen-lockfile in $web" >&2; exit 1; }
out=THIRD_PARTY_LICENSES
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

rule=$(printf '=%.0s' {1..80})

# section <title> <license file or empty> <license name>
section() {
  printf '%s\n%s\n%s\n\n' "$rule" "$1" "$rule"
  if [ -n "$2" ]; then
    sed 's/\r$//' "$2"
  else
    printf 'The package has no license file. Its package.json names the license %s.\n' "$3"
  fi
  printf '\n'
}

# Go: the release binaries are linux/amd64 and linux/arm64, with the same modules.
printf '{{ range . }}{{ .Name }}\t{{ .Version }}\t{{ .LicenseName }}\t{{ .LicensePath }}\n{{ end }}' > "$work/go.tpl"
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go run github.com/google/go-licenses/v2@v2.0.1 report ./cmd/owlee \
  --ignore github.com/coollabsio/owlee --template "$work/go.tpl" 2> "$work/go.log" > "$work/go.tsv" ||
  { cat "$work/go.log" >&2; exit 1; }
LC_ALL=C sort -u "$work/go.tsv" -o "$work/go.tsv"

# Web: walks `dependencies` from apps/web/package.json, resolving each name as Node does, from the package's own
# node_modules up to apps/web/node_modules.
resolve() { # resolve <name> <package dir>
  local dir=$2
  while :; do
    [ -f "$dir/node_modules/$1/package.json" ] && { printf '%s\n' "$dir/node_modules/$1"; return; }
    [ "$dir" = "$web" ] && return 1
    dir=$(dirname "$dir")
  done
}
deps() { jq -r '(.dependencies // {}) + (.optionalDependencies // {}) | keys[]' "$1/package.json"; }

: > "$work/web.tsv"
queue=()
while IFS= read -r name; do queue+=("$name	$web"); done < <(deps "$web")
declare -A seen=()
while [ ${#queue[@]} -gt 0 ]; do
  IFS=$'\t' read -r name from <<< "${queue[0]}"
  queue=("${queue[@]:1}")
  if ! dir=$(resolve "$name" "$from"); then
    # An optional dependency for another platform is not installed.
    jq -e --arg n "$name" '.optionalDependencies[$n]' "$from/package.json" > /dev/null 2>&1 && continue
    echo "cannot find $name, a dependency of $from" >&2
    exit 1
  fi
  [ -n "${seen[$dir]:-}" ] && continue
  seen[$dir]=1
  version=$(jq -r .version "$dir/package.json")
  license=$(jq -r '.license // (.licenses // [] | map(.type // .) | join(" OR ")) // "UNKNOWN"' "$dir/package.json")
  file=$(find "$dir" -maxdepth 1 -type f -iregex '.*/\(license\|licence\|copying\)\(\.[a-z]*\)?' | LC_ALL=C sort | head -n 1)
  printf '%s\t%s\t%s\t%s\n' "$name" "$version" "$license" "$file" >> "$work/web.tsv"
  while IFS= read -r dep; do queue+=("$dep	$dir"); done < <(deps "$dir")
done
LC_ALL=C sort -u "$work/web.tsv" -o "$work/web.tsv"

{
  printf 'Third-party licenses of Owlee\n\n'
  printf 'Owlee is under the Apache License 2.0 (LICENSE). NOTICE names the code that Owlee adapts or serves as it is.\n'
  printf 'This file has the license texts of the Go modules compiled into the owlee binary, of Go, whose standard\n'
  printf 'library and runtime are in the binary too, and of the npm packages bundled into the web app.\n'
  printf 'scripts/third-party-licenses.sh writes it. Do not edit it by hand.\n\n'
  section "Go $(go env GOVERSION | sed 's/^go//') (BSD-3-Clause)" "$(go env GOROOT)/LICENSE" BSD-3-Clause
  while IFS=$'\t' read -r name version license path; do
    section "Go module $name $version ($license)" "$path" "$license"
  done < "$work/go.tsv"
  while IFS=$'\t' read -r name version license path; do
    section "npm package $name $version ($license)" "$path" "$license"
  done < "$work/web.tsv"
} > "$out"

echo "$out: $(wc -l < "$work/go.tsv") Go modules, $(wc -l < "$work/web.tsv") npm packages"
