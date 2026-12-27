#!/bin/sh
# Run in the directory containing the active registry Compose file and .env.
set -eu
umask 077
proxy=${1:-goodcom-npm}
network=tailremote-npm
ip=10.77.73.6
unset NPM_NETWORK NPM_IP COMPOSE_FILE
test -f .env && test -f compose.registry.yaml || {
    echo 'Run from the TailRemote registry Compose directory' >&2
    exit 1
}
grep -qx 'COMPOSE_FILE=compose.registry.yaml' .env
grep -q '^NPM_NETWORK=' .env
grep -q '^NPM_IP=' .env
test "$(docker inspect -f '{{.State.Running}}' "$proxy")" = true
docker compose config --quiet
if ! docker network inspect "$network" >/dev/null 2>&1; then
    # Keep .6 outside the pool even when the proxy is temporarily absent.
    docker network create --internal --subnet 10.77.73.0/29 --ip-range 10.77.73.0/30 "$network"
fi
settings=$(docker network inspect -f '{{.Driver}} {{.Internal}} {{range .IPAM.Config}}{{.Subnet}} {{.IPRange}}{{end}}' "$network")
if [ "$settings" != 'bridge true 10.77.73.0/29 10.77.73.0/30' ]; then
    echo "Unexpected network configuration: $settings" >&2
    exit 1
fi
address() {
    docker inspect -f '{{with index .NetworkSettings.Networks "tailremote-npm"}}{{.IPAddress}}{{end}}' "$proxy"
}
if [ -z "$(address)" ]; then
    docker network connect --ip "$ip" "$network" "$proxy"
fi
test "$(address)" = "$ip"
backup=".env.before-npm-$(date +%s)"
cp .env "$backup"
echo "Backup: $backup"
next=$(mktemp .env.npm.XXXXXX)
trap 'rm -f "$next"' EXIT
sed "s/^NPM_NETWORK=.*/NPM_NETWORK=$network/;s/^NPM_IP=.*/NPM_IP=$ip/" .env >"$next"
docker compose --env-file "$next" config --quiet
mv "$next" .env
docker compose up -d --no-deps --wait --wait-timeout 60 caddy
