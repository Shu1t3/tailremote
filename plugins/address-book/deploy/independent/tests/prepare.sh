#!/bin/sh
set -eu
image=$(docker compose config --images | grep '^ghcr.io/letsencrypt/pebble@')
if [ -n "${DOCKER_DEFAULT_PLATFORM:-}" ]; then
    # Compose may reuse a cached digest for the host architecture under emulation.
    docker compose pull caddy pebble
else
    docker image inspect "$image" >/dev/null 2>&1 || docker pull "$image"
fi
id=$(docker create "$image")
trap 'docker rm "$id" >/dev/null' EXIT
docker cp "$id:/test/config/pebble-config.json" "$LAB_FILES/original.json"
docker cp "$id:/test/certs/pebble.minica.pem" "$LAB_FILES/ca.pem"
sed 's/"httpPort": 5002/"httpPort": 80/; s/"tlsPort": 5001/"tlsPort": 443/' "$LAB_FILES/original.json" > "$LAB_FILES/pebble.json"
