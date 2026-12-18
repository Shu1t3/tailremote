#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
swiftc -parse-as-library Sources/TailAddressBook/*.swift Checks/DeviceCheck.swift -o "$tmp/device-check"
mkdir "$tmp/server"
cp -R ../../server/{*.go,go.mod,go.sum,portal} "$tmp/server/"
cp Checks/swift_test.go "$tmp/server/"
cd "$tmp/server"
SWIFT_DEVICE_CHECK="$tmp/device-check" go test -timeout 30s -run '^TestSwiftDevice$' -v
