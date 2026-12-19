#!/bin/bash
set -euo pipefail
out=$1
case "$2" in
  arm64) export GOARCH=arm64 ;;
  x86_64) export GOARCH=amd64 ;;
  *) exit 2 ;;
esac
mkdir -p "$out"
cd "$(dirname "$0")/../transport"
export CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS="-O2 -mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"
tags=tailrtc
if [[ "${3:-}" == fixture ]]; then tags+=,bookfixture; fi
go build -trimpath -mod=readonly -tags "$tags" -buildmode=c-archive -o "$out/libBookTransport.a" ./mac
echo 'module CBookTransport { header "libBookTransport.h" export * }' > "$out/module.modulemap"
{
    go version
    cat "$(go env GOROOT)/LICENSE"
    go list -mod=readonly -tags tailrtc -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}' ./mac |
        LC_ALL=C sort -u | while read -r module dir; do
            printf '\n%s\n' "$module"
            cat "$dir/LICENSE"
        done
} > "$out/BookTransport-LICENSES.txt"
