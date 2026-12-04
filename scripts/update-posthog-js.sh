#!/usr/bin/env bash
# Replaces the posthog-js scripts that Owlee serves under /api/posthog/static
# with those of one npm release: scripts/update-posthog-js.sh 1.457.10
set -euo pipefail

version=${1:?usage: scripts/update-posthog-js.sh <posthog-js version>}
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "not a release version: $version" >&2; exit 1; }
cd "$(dirname "$0")/.."
target=internal/insights/posthog-js
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

curl -fsS "https://registry.npmjs.org/posthog-js/$version" -o "$work/meta.json"
integrity=$(jq -r .dist.integrity "$work/meta.json")
curl -fsS "https://registry.npmjs.org/posthog-js/-/posthog-js-$version.tgz" -o "$work/package.tgz"
[ "sha512-$(openssl dgst -sha512 -binary "$work/package.tgz" | base64 -w0)" = "$integrity" ] ||
	{ echo "the tarball does not match the registry's integrity" >&2; exit 1; }

files=(dist/array.js dist/web-vitals.js dist/web-vitals-with-attribution.js dist/lazy-recorder.js LICENSE)
tar -xzf "$work/package.tgz" -C "$work" --no-same-owner "${files[@]/#/package/}"
for file in "${files[@]}"; do
	cp "$work/package/$file" "$target/"
done
sed -i "s/^const posthogJSVersion = \".*\"/const posthogJSVersion = \"$version\"/" internal/insights/posthog_static.go
echo "posthog-js $version in $target"
