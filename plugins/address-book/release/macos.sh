#!/bin/bash
# The pilot utility stays separate. Only release builds embed an update key.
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
version=${TR_VERSION:-3.0.0}
[[ "$version" =~ ^[0-9]+[.][0-9]+[.][0-9]+$ ]] || exit 2
export SIGN_IDENTITY=${SIGN_IDENTITY:--} TAILREMOTE_ADDRESS_BOOK=1 ARCH=arm64 TAILREMOTE_UI_TEST=0
./macos/build.sh --release
app=$tmp/TailRemote.app
ditto macos/.build/TailRemote.app "$app"
for key in CFBundleVersion CFBundleShortVersionString; do
    /usr/libexec/PlistBuddy -c "Set :$key $version" "$app/Contents/Info.plist"
done
test -s "$app/Contents/Resources/Web/index.html"
grep -q 'github.com/pion/ice/v4' "$app/Contents/Resources/BookTransport-LICENSES.txt"
grep -aFq '/api/v2/ws/host' "$app/Contents/MacOS/TailRemote"
grep -aFq 'trbook-update' "$app/Contents/MacOS/TailRemote"
mode=local
if [[ -n "${TR_PUBLIC_HEX:-}" ]]; then
    [[ "$TR_PUBLIC_HEX" =~ ^[a-f0-9]{64}$ && "${TR_SEQUENCE:-}" =~ ^[1-9][0-9]*$ ]]
    mode=dmg
    if [[ "$SIGN_IDENTITY" != "-" ]]; then
        [[ "$SIGN_IDENTITY" == "Developer ID Application:"* && -n "${NOTARY_PROFILE:-}" ]]
        mode=zip
    fi
    mkdir -p "$app/Contents/Helpers"
    helper="$app/Contents/Helpers/trbook-update"
    (cd plugins/address-book/native && GOARCH=arm64 go build -mod=readonly -trimpath \
        -ldflags "-X main.publicHex=$TR_PUBLIC_HEX -X main.installedSequence=$TR_SEQUENCE -X main.macFormat=$mode" -o "$helper" ./update)
    if [[ "$mode" == dmg ]]; then
        codesign -f -s - --timestamp=none "$helper"
    fi
fi
if [[ "${mode:-}" == zip ]]; then
    for target in "$helper" "$app"; do
        codesign -f -s "$SIGN_IDENTITY" --options runtime --timestamp "$target"
    done
    ditto -c -k --norsrc --keepParent "$app" "$tmp/notary.zip"
    xcrun notarytool submit "$tmp/notary.zip" --keychain-profile "$NOTARY_PROFILE" --wait
    xcrun stapler staple "$app"
    spctl -a -t execute "$app"
else
    codesign -f -s - --timestamp=none "$app"
fi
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
"$tmp/probe/TailRemote.app/Contents/MacOS/TailRemote" --help >/dev/null
mkdir "$tmp/disk"
ditto "$app" "$tmp/disk/TailRemote.app"
ln -s /Applications "$tmp/disk/Applications"
dmg="TailRemote-$version-macos-arm64.dmg"
hdiutil create -quiet -volname TailRemote -srcfolder "$tmp/disk" -format UDZO "$tmp/$dmg"
if [[ "${mode:-}" == zip ]]; then
    codesign -s "$SIGN_IDENTITY" --timestamp "$tmp/$dmg"
    xcrun notarytool submit "$tmp/$dmg" --keychain-profile "$NOTARY_PROFILE" --wait
    xcrun stapler staple "$tmp/$dmg"
    xcrun stapler validate "$tmp/$dmg"
fi
hdiutil verify -quiet "$tmp/$dmg"
mv "$tmp/$dmg" "$out/"
(cd "$out" && shasum -a 256 "$dmg" > "$dmg.sha256")
