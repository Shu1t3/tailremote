#!/bin/bash
# Pilot only. Keep the bootstrap utility outside the replaceable signed bundle.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../../.." && pwd)
cd "$root"
out=${1:-$root/dist/book}
mkdir -p "$out"
out=$(cd "$out" && pwd)
tmp=$(mktemp -d "$out/.package.XXXXXXXX")
# SwiftPM drops the optional WebRTC lockfile in a TailRTC-only build.
if [[ -f macos/Package.resolved ]]; then cp macos/Package.resolved "$tmp/Package.resolved"; fi
cleanup() {
    if [[ -f "$tmp/Package.resolved" && ! -e macos/Package.resolved ]]; then
        cp "$tmp/Package.resolved" macos/
    fi
    rm -rf "$tmp"
}
trap cleanup EXIT
export SIGN_IDENTITY=- TAILREMOTE_ADDRESS_BOOK=1 ARCH=arm64 TAILREMOTE_UI_TEST=0
./macos/build.sh --release
app=$tmp/TailRemote.app
ditto macos/.build/TailRemote.app "$app"
for key in CFBundleVersion CFBundleShortVersionString; do
    /usr/libexec/PlistBuddy -c "Set :$key 2.3.2" "$app/Contents/Info.plist"
done
test -s "$app/Contents/Resources/Web/index.html"
grep -q 'github.com/pion/ice/v4' "$app/Contents/Resources/BookTransport-LICENSES.txt"
grep -aFq '/api/v2/ws/host' "$app/Contents/MacOS/TailRemote"
grep -aFq 'trbook-update' "$app/Contents/MacOS/TailRemote"
codesign -f -s - --timestamp=none "$app"
codesign --verify --deep --strict "$app"
name=tailremote-book-darwin-arm64.zip
ditto -c -k --norsrc --keepParent "$app" "$tmp/$name"
ditto -x -k "$tmp/$name" "$tmp/probe"
codesign --verify --deep --strict "$tmp/probe/TailRemote.app"
(cd plugins/address-book/native && GOARCH=arm64 go build -mod=readonly -trimpath -o "$tmp/trbook-update" ./update)
"$tmp/trbook-update" pilot darwin-arm64 "$tmp/$name"
install -m 755 "$here/apply-macos.sh" "$tmp/"
(cd "$tmp" && shasum -a 256 "$name" trbook-update apply-macos.sh > "$name.sha256")
mv "$tmp/$name" "$tmp/$name.pilot.pub" "$tmp/$name.pilot.json" "$tmp/$name.sha256" "$tmp/trbook-update" "$tmp/apply-macos.sh" "$out/"
(cd "$out" && shasum -a 256 -c "$name.sha256")
