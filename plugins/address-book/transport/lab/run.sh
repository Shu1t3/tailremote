#!/usr/bin/env bash
# All firewall and trust-store operations are inside disposable containers.
set -euo pipefail
cd "$(dirname "$0")"
lab_root=$PWD
LAB_DIR=$(mktemp -d)
export LAB_DIR COMPOSE_PROJECT_NAME="tr70-$(basename "$LAB_DIR" | tr -cd "a-zA-Z0-9" | tr "A-Z" "a-z")"
cleanup() {
    (cd "$lab_root/net" && docker compose down)
    rm -rf "$LAB_DIR"
}
trap cleanup EXIT
./build.sh
wc -c "$LAB_DIR/bin/"{host,tr-media}
cd net
./start.sh
docker compose exec -d host sh -c 'exec /lab/host >/tmp/host.log 2>&1'
session() {
    if ! docker compose exec -T browser python3 browser.py http://10.77.70.10:8080 "$@"; then
        docker compose exec -T host tail -20 /tmp/host.log >&2
        return 1
    fi
}
session direct
session udp
./udp.sh block
# Sample all containers while the relay is active.
docker stats --no-stream --format '{{.Name}} CPU={{.CPUPerc}} memory={{.MemUsage}}' \
    $(docker compose ps -q) &
stats_pid=$!
session tcp
wait "$stats_pid"
session tls --loss-ms 1000
./udp.sh stats
./udp.sh open
session direct
docker compose exec -T host sh -ec '
    grep -v "input bytes" /tmp/host.log
    test "$(grep -c "closed: tx=" /tmp/host.log)" = 5
'
