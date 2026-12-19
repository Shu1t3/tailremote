#!/bin/sh
# Package a native Linux build from this checkout, without any user profile.
set -eu
export LC_ALL=C
if [ "$#" != 2 ] || [ "${1#/}" = "$1" ] || [ "${2#/}" = "$2" ]; then
    echo "usage: $0 /absolute/cmake-build /absolute/output" >&2
    exit 2
fi
build=$1
out=$2
here=$(dirname "$(readlink -f "$0")")
root=$(realpath "$here/../../..")
case $(uname -m) in
    x86_64) arch=amd64 ;;
    aarch64) arch=arm64 ;;
    *) echo "Unsupported architecture" >&2; exit 1 ;;
esac
"$build/tailremote" --help | grep -q 'tailremote book' || {
    echo 'Build the native target with -DTAILREMOTE_ADDRESS_BOOK=ON' >&2
    exit 1
}
for artifact in tailremote libtrbook.so trbook-admin trbook-update; do
    machine=$(readelf -h "$build/$artifact" | sed -n 's/^ *Machine: *//p')
    case "$arch:$machine" in
        amd64:*X86-64|arm64:AArch64) ;;
        *) echo "Unexpected ELF machine: $artifact ($machine)" >&2; exit 1 ;;
    esac
done
mkdir -p "$out"
tmp=$(mktemp -d "$out/.package.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
name=tailremote-book-linux-$arch
pkg=$tmp/$name
mkdir -p "$pkg/web/i18n"
install -m 755 "$build/tailremote" "$pkg/tailremote-host"
install -m 755 "$here/apply-linux.sh" "$build/trbook-update" "$build/trbook-admin" "$build/libtrbook.so" "$pkg/"
install -m 644 "$root/LICENSE" "$here/linux.md" "$pkg/"
install -m 644 "$root"/web/*.js "$root"/web/*.css "$root"/web/icon*.png "$root"/web/icon.svg \
    "$root/web/index.html" "$root/web/viewer.webmanifest" "$pkg/web/"
install -m 644 "$root"/web/i18n/*.json "$pkg/web/i18n/"
cat >"$pkg/tailremote" <<'LAUNCHER'
#!/bin/sh
set -eu
dir=$(dirname "$(readlink -f "$0")")
if [ "$#" = 0 ] && [ -z "${WAYLAND_DISPLAY:-}" ]; then set -- up; fi
if [ "${1:-}" = up ]; then
    shift
    exec "$dir/tailremote-host" up --web-dir "$dir/web" "$@"
fi
exec "$dir/tailremote-host" "$@"
LAUNCHER
chmod 755 "$pkg/tailremote"
(
    cd "$pkg"
    ./tailremote --version > VERSION
    sha256sum LICENSE VERSION linux.md tailremote tailremote-host trbook-admin trbook-update apply-linux.sh libtrbook.so web/*.* web/i18n/*.json > SHA256SUMS
)
(
    cd "$tmp"
    tar --owner=0 --group=0 --numeric-owner -czf "$name.tar.gz" "$name"
    sha256sum "$name.tar.gz" > "$name.tar.gz.sha256"
    mv "$name.tar.gz" "$name.tar.gz.sha256" "$out/"
)
