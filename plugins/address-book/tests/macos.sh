#!/bin/bash
set -euo pipefail
root="$(cd "$(dirname "$0")/../../.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
mkdir macos
cp -R "$root/macos/Sources" "$root/macos/Package.swift" macos/
for dir in tailrtc shared plugins; do ln -s "$root/$dir" "$dir"; done
ln -s "$root/macos/Tests" macos/Tests
# Keep the real host, dependencies and HTTP client. Replace only the UI entry point.
src=macos/Sources/TailRemote
sed -i '' '/^@main$/d' "$src/App.swift"
cp "$root/macos/Tests/HostHTTPServerTests/HTTPTestClient.swift" plugins/address-book/tests/Boundary.swift "$src/"
export TAILREMOTE_SKIP_WEBRTC=1
for mode in 1 0; do
    export TAILREMOTE_ADDRESS_BOOK="$mode"
    swift run --package-path macos TailRemote "$mode"
done
