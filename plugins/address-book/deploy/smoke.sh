#!/usr/bin/env bash
# Run only against fresh, disposable volumes. No Docker Compose project is touched.
set -euo pipefail

image=${1:?Pass an image tag or digest}
data=$(docker volume create)
container=
restored=
cleanup() {
  if [[ -n "$container" ]]; then docker rm -f "$container" >/dev/null; fi
  docker volume rm "$data" ${restored:+"$restored"} >/dev/null
}
trap cleanup EXIT

origin=https://server.example.test
export TAILREMOTE_ORIGIN=$origin
export TAILREMOTE_SERVER_SECRET=123456
args=(--read-only --cap-drop=ALL --security-opt=no-new-privileges -e TAILREMOTE_SERVER_SECRET -e TAILREMOTE_ORIGIN)

start() {
  if [[ -n "$container" ]]; then
    docker rm -f "$container" >/dev/null
    container=
  fi
  container=$(docker run -d "${args[@]}" -p 127.0.0.1::8080 -v "$1:/data" "$image")
  api="http://$(docker port "$container" 8080/tcp)"
  for _ in {1..30}; do
    if curl -fs "$api/readyz" >/dev/null && docker exec "$container" /server healthcheck; then
      return
    fi
    sleep 1
  done
  docker logs "$container" >&2
  exit 1
}

check_session() {
  local status
  status=$(curl -sS -o /dev/null -w '%{http_code}' -H "Origin: $origin" -H "Cookie: $cookie" "$api/api/v1/sessions/current")
  if [[ "$status" != "$1" ]]; then
    echo "Expected session status $1, got $status" >&2
    exit 1
  fi
}

login() {
  cookie=$(curl -fsS -D - -o /dev/null -H "Origin: $origin" -H "Content-Type: application/json" \
    -d '{"secret":"123456"}' "$api/api/v1/auth" | awk 'tolower($1)=="set-cookie:" {split($2,c,";"); print c[1]}')
  test -n "$cookie"
  curl -fsS -H "Cookie: $cookie" "$api/api/v1/devices" | grep -Fq '"devices":[]'
}

check_book() {
  curl -fsS -H "Cookie: $cookie" "$api/api/v1/snapshot" | grep -q '"host":"desktop.example.test"'
}

start "$data"
docker exec "$container" /server diagnostics | grep -q '"staleRegistrations":0'
curl -fsS "$api/" | grep -q '/app.js'
for asset in app.js book.js worker.js style.css devices.svg icon.svg; do
  curl -fsS "$api/$asset" >/dev/null
done
login
curl -fsS -H "Cookie: $cookie" -H "Origin: $origin" -H "Content-Type: application/json" \
  -d '{"name":"Test","scheme":"https","host":"desktop.example.test","port":7443,"folderId":"","tags":[],"note":""}' \
  "$api/api/v1/entries" >/dev/null
check_book
check_session 200
docker exec "$container" /server backup /data/save.db
start "$data"
check_session 200
check_book
TAILREMOTE_SERVER_SECRET=234567
start "$data"
check_session 401

# Restore the snapshot with the original secret. Old sessions must stay invalid.
TAILREMOTE_SERVER_SECRET=123456
restored=$(docker volume create)
docker run --rm "${args[@]}" -v "$restored:/data" -v "$data:/snapshots:ro" "$image" restore /snapshots/save.db
start "$restored"
check_session 401
login
check_book
echo "Container lifecycle OK"
