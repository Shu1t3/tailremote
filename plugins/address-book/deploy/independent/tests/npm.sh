#!/usr/bin/env bash
# Test the packaged overlay with NPM-style headers and Certbot's relative links.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
if [[ ${1:?pass the pilot tar.gz or registry compose file} == *.yaml ]]; then
    cp "$1" "$tmp/compose.registry.yaml"
else
    tar -xzf "$1" -C "$tmp"
fi
if [[ -f "$tmp/compose.registry.yaml" ]]; then
    cd "$tmp"
    export COMPOSE_FILE=compose.registry.yaml:lab.yaml
elif [[ -f "$tmp/tailremote-images.tar" ]]; then
    cd "$tmp"
    docker load -i tailremote-images.tar
    export COMPOSE_FILE=compose.pilot.yaml:lab.yaml
else
    cd "$tmp/tailremote-independent"
fi
export COMPOSE_PROJECT_NAME="trnpm-$(openssl rand -hex 6)"
export NPM_NETWORK="${COMPOSE_PROJECT_NAME}_proxy"
nginx=nginx@sha256:25a0ee122bb000ec1286aa01f6dd34c8e01fb1a2c730e723398c513093cdc2c8
mkdir -p live/npm-5 archive/npm-5
openssl req -new -x509 -nodes -newkey rsa:2048 -subj /CN=lab -days 1 -keyout ca.key -out ca.pem
issue() {
    local name=$1 dest=$2
    printf 'subjectAltName=DNS:%s.lab.test\nbasicConstraints=CA:FALSE\n' "$name" >ext
    openssl req -new -nodes -newkey rsa:2048 -subj "/CN=$name.lab.test" -keyout "$dest/privkey1.pem" -out req
    openssl x509 -req -in req -CA ca.pem -CAkey ca.key -CAcreateserial -days 1 -extfile ext -out "$dest/fullchain1.pem"
}
issue book .
issue turn archive/npm-5
for f in privkey fullchain; do ln -s "../../archive/npm-5/${f}1.pem" "live/npm-5/$f.pem"; done
cat >.env <<ENV
COMPOSE_FILE=compose.yaml:compose.npm.yaml:lab.yaml
NPM_NETWORK=$NPM_NETWORK
NPM_IP=10.77.73.6
NPM_TURN_CERT=npm-5
NPM_LE_DIR=$PWD
BOOK_DOMAIN=book.lab.test
TURN_DOMAIN=turn.lab.test
TURN_PUBLIC_IP=10.77.72.12
TAILREMOTE_SERVER_SECRET=private-lab-only-77
ENV
cat >lab.yaml <<EOF2
services:
  init:
    environment: {LAB_ONLY: "1"}
  coturn:
    environment: {LAB_ONLY: "1"}
    ports: !reset []
  proxy:
    image: $nginx
    depends_on: [caddy]
    volumes:
      - ./nginx.conf:/etc/nginx/conf.d/default.conf:ro
      - ./privkey1.pem:/key.pem:ro
      - ./fullchain1.pem:/cert.pem:ro
    networks:
      npm:
        ipv4_address: 10.77.73.6
      edge:
        aliases: [book.lab.test]
networks:
  edge: {internal: true}
  relay: {internal: true}
EOF2
cat >nginx.conf <<'NGINX'
server {
    listen 443 ssl;
    ssl_certificate /cert.pem;
    ssl_certificate_key /key.pem;
    location / {
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_pass http://tailremote-gateway:8080;
    }
}
NGINX
docker compose config --format json | python3 -c '
import json,sys
cfg=json.load(sys.stdin)
assert all(not s.get("ports") for s in cfg["services"].values())
assert set(cfg["services"]["caddy"]["networks"])=={"npm","backend"}
assert set(cfg["services"]["server"]["networks"])=={"backend"}
'
docker network create --internal --subnet 10.77.73.0/29 --ip-range 10.77.73.0/30 "$NPM_NETWORK"
cleanup() {
    docker compose down -v --timeout 5
    docker network rm "$NPM_NETWORK"
    rm -rf "$tmp"
}
trap cleanup EXIT
if [[ -f compose.registry.yaml ]]; then
    docker compose up -d --pull always --wait --wait-timeout 160
else
    if [[ -f tailremote-images.tar ]]; then
        docker compose --profile tools -f compose.pilot.yaml config --format json | python3 -c '
import sys,json
services=json.load(sys.stdin)["services"]
assert len(services)==6
assert all("build" not in s and s["pull_policy"]=="never" and s["platform"]=="linux/amd64" for s in services.values())
assert set(k for k,v in services.items() if v.get("ports"))=={"coturn"}
'
    else
        docker compose --profile tools build
    fi
    docker compose up -d --wait --wait-timeout 140 --no-build
fi
docker compose run --rm -T --no-deps -v "$PWD/ca.pem:/ca.pem:ro" -e SSL_CERT_FILE=/ca.pem check
# Recreate the proxy and check the trust boundary during its absence.
docker compose stop proxy
docker compose rm -f proxy
docker run --rm --network "$NPM_NETWORK" --entrypoint sh "$nginx" -c '
result=$(wget -S -O- --header="Host: book.lab.test" --header="X-Real-IP: 192.0.2.1" --header="X-Forwarded-Proto: https" http://tailremote-gateway:8080/ 2>&1)
echo "$result" | grep "403 Forbidden"'
docker compose up -d --no-deps proxy
docker compose restart proxy
docker compose run --rm -T --no-deps -v "$PWD/ca.pem:/ca.pem:ro" -e SSL_CERT_FILE=/ca.pem check
docker compose exec -T coturn bash /turn/health.sh
echo 'Nginx HTTPS, WSS, peer restriction and Certbot TURN OK'
