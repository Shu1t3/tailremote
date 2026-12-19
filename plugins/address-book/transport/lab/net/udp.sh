#!/bin/sh
# Never modify host firewall rules. Both targets live in the isolated lab.
set -eu
cd "$(dirname "$0")"
for node in browser host; do
    echo "$node"
    docker compose exec -T "$node" sh -eu -s "$1" <<'FIREWALL'
set -- "$1" '!' -o lo -p udp -j DROP
op=$1; shift
case "$op" in
    block)
        iptables -C OUTPUT "$@" 2>/dev/null || iptables -I OUTPUT "$@"
        iptables -C OUTPUT "$@"
        python3 - <<'PROBE'
import socket
try:
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as probe:
        probe.sendto(b"probe", ("10.77.70.12", 49999))
except PermissionError:
    pass  # Linux can report the local OUTPUT drop synchronously.
PROBE
        iptables -nvxL OUTPUT | awk '$3=="DROP" && $4=="udp" && $1>0 {ok=1} END{exit !ok}'
        ;;
    open)
        if iptables -C OUTPUT "$@" 2>/dev/null; then iptables -D OUTPUT "$@"; fi
        ;;
    stats) ;;
    *) exit 2 ;;
esac
iptables -nvxL OUTPUT
FIREWALL
done
