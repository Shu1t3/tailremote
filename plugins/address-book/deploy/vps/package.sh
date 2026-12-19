#!/usr/bin/env bash
# Build the self-contained server payload away from the working .env and data.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-"$here/../../../../dist/book"}
mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pkg=$work/tailremote-vps
mkdir -p "$pkg/runtime" "$pkg/serve"
install -d -m 700 "$pkg/runtime/data"
touch "$pkg/runtime/data/.keep"
cp "$here/compose.yaml" "$here/README.md" "$pkg/"
cp "$here/serve/serve.json" "$pkg/serve/"
cp "$here/runtime/"{Dockerfile,.dockerignore} "$pkg/runtime/"
install -m 600 "$here/.env.example" "$pkg/.env"
cd "$here/../../server"
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -mod=readonly -trimpath -o "$pkg/runtime/server-$arch" .
done
cd "$work"
COPYFILE_DISABLE=1 tar -czf tailremote-vps.tar.gz tailremote-vps
mv tailremote-vps.tar.gz "$out/"
cd "$out"
if command -v sha256sum >/dev/null; then sha256sum tailremote-vps.tar.gz > tailremote-vps.tar.gz.sha256
else shasum -a 256 tailremote-vps.tar.gz > tailremote-vps.tar.gz.sha256; fi
cat tailremote-vps.tar.gz.sha256
