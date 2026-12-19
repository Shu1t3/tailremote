#!/usr/bin/env bash
# Build the isolated Linux pair without changing the app build or installing anything.
set -euo pipefail
cd "$(dirname "$0")"
: "${LAB_DIR:?Set LAB_DIR to an absolute, disposable directory}"
case "$LAB_DIR" in /*) ;; *) exit 2 ;; esac
LAB_DIR="$LAB_DIR/bin"
mkdir -p "$LAB_DIR"
case "$(docker info --format '{{.Architecture}}')" in
    arm64|aarch64) arch=arm64 ;;
    x86_64|amd64) arch=amd64 ;;
    *) echo 'Expected Docker on arm64 or amd64' >&2; exit 1 ;;
esac
GOARCH=$arch GOOS=linux CGO_ENABLED=0 go build -mod=readonly -trimpath -o "$LAB_DIR/host" .
cp browser.py "$LAB_DIR/"
./media/sample.sh "$LAB_DIR/sample.h264"
cd ../../../..
media=plugins/address-book/transport/lab/media
context=$(mktemp -d)
trap 'rm -rf "$context"' EXIT
mkdir -p "$context/tailrtc" "$context/$media"
cp -R tailrtc/{CMakeLists.txt,include,src} "$context/tailrtc/"
cp "$media"/{CMakeLists.txt,main.c} "$context/$media/"
docker build -f "$media/Dockerfile" --output "type=local,dest=$LAB_DIR" "$context"
