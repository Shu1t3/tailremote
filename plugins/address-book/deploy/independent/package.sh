#!/usr/bin/env bash
# Build outside the checkout. Never read a live .env or copy a database.
set -euo pipefail
cd "$(dirname "$0")"
out=${1:-../../../../dist/book}
mkdir -p "$out"
out=$(cd "$out" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
pkg=$tmp/tailremote-independent
mkdir -p "$pkg/runtime/turn" "$tmp/server/portal/viewer/i18n"
cp ../../server/{*.go,go.mod,go.sum} "$tmp/server/"
cp -R ../../server/portal/. "$tmp/server/portal/"
cp ../../../../web/*.{html,css,js,png,svg,webmanifest} "$tmp/server/portal/viewer/"
cp ../../../../web/i18n/*.json "$tmp/server/portal/viewer/i18n/"
cp Caddyfile Caddyfile.npm compose.npm.yaml NPM.md README.md ../transition.md .env.example ../../../../LICENSE "$pkg/"
mkdir -p "$pkg/licenses/go"
cp "$(go env GOROOT)/LICENSE" "$pkg/licenses/go/"
install -m 600 .env.example "$pkg/.env"
cp turn/*.sh "$pkg/runtime/turn/"
sed 's|context: ../../../..$|context: ./runtime|; s|dockerfile: plugins/address-book/deploy/independent/runtime/Dockerfile|dockerfile: Dockerfile|' compose.yaml >"$pkg/compose.yaml"
# Copy each prebuilt file directly into its target. Parallel Bake builds
# must not depend on a shared intermediate directory populated by COPY.
sed -n '/^FROM scratch AS setup/,$p' runtime/Dockerfile | sed '
    /^FROM /a\
ARG TARGETARCH
    /^COPY --from=build / {
        s|--from=build ||
        s|/out/data/|data/|
        s|/out/turn/|turn/|
        s|/out/|bin/${TARGETARCH}/|
    }
' >"$pkg/runtime/Dockerfile"
mkdir -m 700 "$pkg/runtime/data"
touch "$pkg/runtime/data/.keep"
printf '%s\n' '**' '!bin/*/*' '!turn/*.sh' '!data/.keep' >"$pkg/runtime/.dockerignore"
for arch in arm64 amd64; do
    dest=$pkg/runtime/bin/$arch
    mkdir -p "$dest"
    export GOOS=linux GOARCH=$arch CGO_ENABLED=0
    for name in init export; do
        (cd "$name" && go build -mod=readonly -trimpath -o "$dest/$name" .)
    done
    (cd "$tmp/server" && go build -mod=readonly -trimpath -o "$dest/server" .)
    (cd ../../server && go build -mod=readonly -trimpath -o "$dest/check" ./cmd/check)
    for file in init export server check; do
        test -s "$dest/$file" && test -x "$dest/$file" || { echo "Missing executable: $arch/$file" >&2; exit 1; }
    done
    (cd ../../server && go list -mod=readonly -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}' . ./cmd/check) |
        sort -u | while read -r module dir; do
            [[ -d "$pkg/licenses/$module" ]] && continue
            mkdir -p "$pkg/licenses/$module"
            cp "$dir"/LICENSE* "$pkg/licenses/$module/"
        done
done
signer=$PWD/../../native
cd "$tmp"
file=tailremote-independent.tar.gz
COPYFILE_DISABLE=1 tar --format=ustar -czf "$file" tailremote-independent
(cd "$signer" && unset GOOS GOARCH CGO_ENABLED && go run -mod=readonly ./update pilot server-compose "$tmp/$file")
mv "$file" "$file.pilot.json" "$file.pilot.pub" "$out/"
cd "$out"
if command -v sha256sum >/dev/null; then sha256sum "$file" > "$file.sha256"
else shasum -a 256 "$file" > "$file.sha256"; fi
cat "$file.sha256"
