#!/usr/bin/env bash
# Build the isolated Linux fixture, never an installer or a system service.
set -euo pipefail
cd "$(dirname "$0")"
: "${LAB_DIR:?Set LAB_DIR to an absolute, disposable directory}"
case "$LAB_DIR" in /*) ;; *) exit 2 ;; esac
out="$LAB_DIR/bin"
mkdir -p "$out"
./lab/media/sample.sh "$out/sample.h264"
# Exactly 160 bytes per 20 ms packet, no Ogg headers.
ffmpeg -nostdin -loglevel error -f lavfi -i sine=frequency=440:sample_rate=48000:duration=1 \
    -c:a libopus -frame_duration 20 -b:a 64k -vbr off -map 0:a -f data "$out/sample.opus"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/tailrtc" "$tmp/transport/e2e/host" "$tmp/transport/signal"
cp -R ../../../tailrtc/{CMakeLists.txt,include,src} "$tmp/tailrtc/"
cp ./{*.go,*.h,*.c,go.mod,go.sum} "$tmp/transport/"
cp signal/*.go "$tmp/transport/signal/"
cp e2e/host/*.go "$tmp/transport/e2e/host/"
go mod vendor -o "$tmp/transport/vendor"
docker build --build-arg "PACKAGE=${1:-./e2e/host}" -f Dockerfile --output "type=local,dest=$out" "$tmp"
