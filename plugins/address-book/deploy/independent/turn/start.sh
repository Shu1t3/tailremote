#!/bin/bash
# Coturn runs as nobody. Only the private tmpfs contains the rendered config.
set -euo pipefail
umask 077
ip=10.77.72.12
[[ $TURN_DOMAIN =~ ^[a-zA-Z0-9.-]+$ && $TURN_PUBLIC_IP =~ ^[0-9.]+$ ]]
[[ $TURN_MIN_PORT =~ ^[0-9]+$ && $TURN_MAX_PORT =~ ^[0-9]+$ ]]
secret=$(cat /keys/secret)
[[ $secret =~ ^[[:xdigit:]]{64}$ ]]
{
    cat <<CONF
listening-ip=$ip
relay-ip=$ip
realm=$TURN_DOMAIN
listening-port=3478
tls-listening-port=5349
min-port=$TURN_MIN_PORT
max-port=$TURN_MAX_PORT
cert=/tls/current/turn.crt
pkey=/tls/current/turn.key
fingerprint
use-auth-secret
static-auth-secret=$secret
no-dynamic-ip-list
no-dynamic-realms
no-auth-pings
no-tcp-relay
no-dtls
no-cli
no-multicast-peers
max-allocate-timeout=15
max-allocate-lifetime=600
user-quota=8
total-quota=64
max-bps=4000000
bps-capacity=64000000
relay-threads=2
pidfile=/tmp/coturn.pid
log-file=stdout
CONF
    # Public relay candidates for two users of this same server are mapped
    # back to the private relay address. Allow only this peer within Docker.
    echo "allowed-peer-ip=$ip"
    if [[ ${LAB_ONLY:-0} == 1 ]]; then
        [[ $TURN_PUBLIC_IP == "$ip" ]]
        echo 'denied-peer-ip=0.0.0.0-255.255.255.255'
    else
        echo "external-ip=$TURN_PUBLIC_IP/$ip"
        cat <<'ACL'
denied-peer-ip=0.0.0.0-0.255.255.255
denied-peer-ip=10.0.0.0-10.255.255.255
denied-peer-ip=100.64.0.0-100.127.255.255
denied-peer-ip=127.0.0.0-127.255.255.255
denied-peer-ip=168.63.129.16
denied-peer-ip=169.254.0.0-169.254.255.255
denied-peer-ip=172.16.0.0-172.31.255.255
denied-peer-ip=192.0.0.0-192.0.0.255
denied-peer-ip=192.0.2.0-192.0.2.255
denied-peer-ip=192.88.99.0-192.88.99.255
denied-peer-ip=192.168.0.0-192.168.255.255
denied-peer-ip=198.18.0.0-198.19.255.255
denied-peer-ip=198.51.100.0-198.51.100.255
denied-peer-ip=203.0.113.0-203.0.113.255
denied-peer-ip=224.0.0.0-255.255.255.255
ACL
    fi
    echo 'denied-peer-ip=::-ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff'
} >/tmp/turnserver.conf
unset secret

until [[ -r /tls/current/turn.crt && -r /tls/current/turn.key ]]; do sleep 2; done
pair=$(readlink /tls/current)
# Never send coturn's session logs (client addresses and TURN usernames) to Docker.
/relay -c /tmp/turnserver.conf >/dev/null 2>&1 &
pid=$!
trap 'kill -TERM "$pid" 2>/dev/null || true; wait "$pid" || true; exit 0' TERM INT
while kill -0 "$pid" 2>/dev/null; do
    sleep 5 &
    wait "$!"
    next=$(readlink /tls/current)
    if [[ $next != "$pair" ]]; then
        # coturn 4.7 reloads certificates on USR2 without draining allocations.
        kill -USR2 "$pid"
        pair=$next
    fi
done
echo 'coturn stopped unexpectedly' >&2
exit 1
