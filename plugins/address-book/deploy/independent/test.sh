#!/usr/bin/env bash
# Use a private project and fresh volumes. No published ports or real DNS.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
LAB_FILES=$(mktemp -d)
export LAB_FILES
trap 'rm -rf "$LAB_FILES"' EXIT
if [[ $# == 1 ]]; then
    tar -xzf "$1" -C "$LAB_FILES"
    cd "$LAB_FILES/tailremote-independent"
else
    cd "$here"
fi
export COMPOSE_PROJECT_NAME="tr72-$(openssl rand -hex 6)"
export COMPOSE_FILE="$PWD/compose.yaml:$here/tests/lab.yaml"
export BOOK_DOMAIN=book.lab.test TURN_DOMAIN=turn.lab.test TURN_PUBLIC_IP=10.77.72.12
export TURN_MIN_PORT=49160 TURN_MAX_PORT=49179 TAILREMOTE_SERVER_SECRET=private-lab-only-72
export TAILREMOTE_DISABLE_BOOK_CACHE=0
unset COMPOSE_PROFILES
cp "$here/tests/acme" "$LAB_FILES/"
sh "$here/tests/prepare.sh"
docker compose config --format json | python3 -c '
import json,sys
cfg=json.load(sys.stdin)
assert all(not s.get("ports") for s in cfg["services"].values())
assert all(n.get("internal") for n in cfg["networks"].values())
'
cleanup() {
    docker compose down -v --timeout 5
    rm -rf "$LAB_FILES"
}
trap cleanup EXIT
docker compose --profile tools build
docker compose up -d --wait --wait-timeout 160 --no-build

# The management endpoint certificate is signed by Pebble's bundled test CA.
docker run --rm --network "${COMPOSE_PROJECT_NAME}_edge" -v "$LAB_FILES/ca.pem:/pebble.pem:ro" \
    --entrypoint /bin/bash "${COMPOSE_PROJECT_NAME}-check" -ec '
    printf "GET /roots/0 HTTP/1.1\r\nHost: pebble\r\nConnection: close\r\n\r\n" |
    openssl s_client -connect pebble:15000 -CAfile /pebble.pem -verify_hostname pebble -verify_return_error -quiet
' | sed -n '/BEGIN CERTIFICATE/,/END CERTIFICATE/p' >"$LAB_FILES/root.pem"
chmod 644 "$LAB_FILES/root.pem"
check_book() {
    docker compose run --rm -T --no-deps -v "$LAB_FILES/root.pem:/ca.pem:ro" -e SSL_CERT_FILE=/ca.pem check
}
check_book
docker compose exec -T coturn /auth | docker run --rm -i --network "${COMPOSE_PROJECT_NAME}_relay" \
    -v "$LAB_FILES/root.pem:/ca.pem:ro" -e PROBE_CA=/ca.pem -e TURN_DOMAIN -e TURN_PUBLIC_IP \
    --entrypoint /bin/bash "${COMPOSE_PROJECT_NAME}-check" /probe.sh external

# A live allocation and authentication of a new allocation are separate.
docker compose exec -T coturn bash /dev/stdin <"$here/tests/expiry.sh"
diag() { docker compose exec -T server /server diagnostics; }
diag | grep -q '"relayStatus":"ready"'
docker compose exec -T coturn rm -f /status/ready
diag | grep -q '"relayStatus":"degraded"'
check_book
echo "Portal and WSS remain available with degraded TURN"

# Force a new ACME order on this isolated test project only.
pair() { docker compose exec -T coturn readlink /tls/current; }
previous=$(pair)
docker compose exec -T caddy mv /data/caddy/certificates/pebble-14000-dir/turn.lab.test /tmp/old
docker compose restart caddy
for _ in {1..45}; do
    if [[ $(pair) != "$previous" ]] && docker compose exec -T coturn bash /turn/health.sh; then break; fi
    sleep 2
done
[[ $(pair) != "$previous" ]]
docker compose exec -T coturn bash /turn/health.sh
echo "ACME replacement and TURN certificate reload OK"

key_hash() { docker compose exec -T coturn sha256sum /keys/secret; }
key=$(key_hash)
current=$(pair)
docker compose exec -T server /server backup /data/check.db
docker compose cp server:/data/check.db "$LAB_FILES/before.db"
docker compose up -d --no-build --force-recreate --wait --wait-timeout 125 server caddy export coturn
docker compose cp server:/data/check.db "$LAB_FILES/after.db"
cmp "$LAB_FILES/before.db" "$LAB_FILES/after.db"
[[ $(key_hash) == "$key" && $(pair) == "$current" ]]
check_book
diag | grep '"relayStatus":"ready"'
echo "Recreation, database snapshot, TURN key and certificate persistence OK"
