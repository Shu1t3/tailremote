#!/usr/bin/env bash
# Synthetic media only. All services are private and disposable.
set -euo pipefail
cd "$(dirname "$0")"
deploy=$(cd ../../deploy/independent && pwd)
LAB_FILES=$(mktemp -d)
export LAB_FILES
export LAB_DIR="$LAB_FILES" COMPOSE_PROJECT_NAME="tr74-$(openssl rand -hex 6)"
export COMPOSE_FILE="$deploy/compose.yaml:$deploy/tests/lab.yaml:$PWD/compose.yaml"
export BOOK_DOMAIN=book.lab.test TURN_DOMAIN=turn.lab.test TURN_PUBLIC_IP=10.77.72.12
export TURN_MIN_PORT=49160 TURN_MAX_PORT=49179 TAILREMOTE_SERVER_SECRET=private-lab-only-74
export TAILREMOTE_DISABLE_BOOK_CACHE=0
unset COMPOSE_PROFILES
cleanup() {
    docker compose down -v --timeout 5
    rm -rf "$LAB_FILES"
}
trap cleanup EXIT
mkdir -p "$LAB_FILES/bin"
cp "$deploy/tests/acme" "$LAB_FILES/"
sh "$deploy/tests/prepare.sh"
docker compose config --format json | python3 -c '
import json,sys
cfg=json.load(sys.stdin)
assert all(not s.get("ports") for s in cfg["services"].values())
assert all(n.get("internal") for n in cfg["networks"].values())
'
docker compose --profile tools build
docker compose up -d --wait --wait-timeout 160 --no-build
docker run --rm --network "${COMPOSE_PROJECT_NAME}_edge" -v "$LAB_FILES/ca.pem:/pebble.pem:ro" \
    --entrypoint /bin/bash "${COMPOSE_PROJECT_NAME}-check" -ec '
    printf "GET /roots/0 HTTP/1.1\r\nHost: pebble\r\nConnection: close\r\n\r\n" |
    openssl s_client -connect pebble:15000 -CAfile /pebble.pem -verify_hostname pebble -verify_return_error -quiet
' | sed -n '/BEGIN CERTIFICATE/,/END CERTIFICATE/p' >"$LAB_FILES/bin/ca.crt"
chmod 644 "$LAB_FILES/bin/ca.crt"
docker compose exec -T browser sh -eu <<'NSS'
ip route replace default via 10.77.72.9 dev eth0
for db in "$HOME/.pki/nssdb" "$HOME/.local/share/pki/nssdb"; do
  mkdir -p "$db"
  certutil -N -d "sql:$db" --empty-password
  certutil -A -d "sql:$db" -n lab -t C,, -i /lab/ca.crt
done
chromium --version
NSS
(cd .. && ./build.sh ./e2e/host)
cp browser.py "$LAB_FILES/bin/"
docker compose exec -d host sh -c 'echo $$ >/tmp/host.pid; exec /lab/host >/tmp/host.log 2>&1'
hostlog() { docker compose exec -T host cat /tmp/host.log; }
for i in {1..50}; do
    id=$(hostlog | awk '/^pending / {print $2; exit}')
    [[ -z "$id" ]] || break
    sleep .2
done
[[ "$id" =~ ^[0-9]{12}$ ]] || { hostlog; exit 1; }
docker compose exec -T browser python3 browser.py "$id" probe
[[ $(hostlog | grep -cx probed) == 1 ]]
if hostlog | grep -Eq '^(started|input|pair|closed)'; then exit 1; fi
docker compose exec -T host sh -c 'kill -USR1 "$(cat /tmp/host.pid)"'
for i in {1..50}; do
    if hostlog | grep -qx "online $id"; then break; fi
    sleep .2
done
hostlog | grep -qx "online $id"
session() {
    local mode=$1 before
    before=$(hostlog | wc -l)
    if ! docker compose exec -T browser python3 browser.py "$id" "$mode"; then
        hostlog | tail -25 >&2
        return 1
    fi
    sleep 1
    local output
    output=$(hostlog | tail -n "+$((before+1))")
    printf '%s\n' "$output"
    for line in started input 'quality 15' 'display 2' 'audio false' 'audio true' closed; do
        grep -qx "$line" <<<"$output"
    done
    if grep -qx offline <<<"$output"; then return 1; fi
    grep -qx "protocol ${mode%.*}" <<<"$output"
}
# Constrain only disposable client namespaces. Verify the selected path
# independently in Chromium and the host, including both relay candidates.
restrict() {
    for node in browser host; do
        docker compose exec -T "$node" sh -ec '
          iptables -F OUTPUT
          case "$1" in
            udp) iptables -A OUTPUT -d 10.77.72.12 -p tcp -j REJECT ;;
            tls) iptables -A OUTPUT -d 10.77.72.12 -p tcp --dport 3478 -j REJECT
                 iptables -A OUTPUT -d 10.77.72.12 -p udp -j REJECT ;;
          esac' sh "$1"
    done
}
session direct
restrict udp
session udp
restrict tls
session tls
restrict open
session direct.revoke
session direct
