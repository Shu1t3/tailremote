#!/usr/bin/env bash
# Test an actual migration and rollback without using the local Compose project.
set -euo pipefail
previous=${1:?Pass previous server image (stage 3 or later)}
candidate=${2:?Pass candidate server image}
if [[ $(docker image inspect -f '{{.Id}}' "$previous") == "$(docker image inspect -f '{{.Id}}' "$candidate")" ]]; then
  echo "Expected two different local images" >&2
  exit 2
fi
container=
rollback=
transition=
data=$(docker volume create)
stop() {
  if [[ -n "$container" ]]; then
    docker stop -t 10 "$container" >/dev/null
    docker rm "$container" >/dev/null
    container=
  fi
}
cleanup() {
  if [[ -n "$container" ]]; then docker rm -f "$container" >/dev/null || true; fi
  docker volume rm "$data" ${rollback:+"$rollback"} ${transition:+"$transition"} >/dev/null
}
trap cleanup EXIT
export TAILREMOTE_SERVER_SECRET=123456 TAILREMOTE_ORIGIN=https://migration.example.test
options=(--read-only --cap-drop=ALL --security-opt=no-new-privileges -e TAILREMOTE_SERVER_SECRET -e TAILREMOTE_ORIGIN)
headers=(-H "Origin: $TAILREMOTE_ORIGIN" -H "Content-Type: application/json")
start() {
  container=$(docker run -d "${options[@]}" -p 127.0.0.1::8080 -v "$2:/data" "$1")
  api="http://$(docker port "$container" 8080/tcp)/api/v1"
  for _ in {1..30}; do
    if docker exec "$container" /server healthcheck 2>/dev/null; then return; fi
    sleep 1
  done
  echo "Health check failed for $1" >&2
  exit 1
}
login() {
  cookie=$(curl -fsS -D - -o /dev/null "${headers[@]}" -d '{"secret":"123456"}' "$api/auth" |
    awk 'tolower($1)=="set-cookie:" {split($2,c,";"); print c[1]}')
  test -n "$cookie"
}
session() {
  local code
  code=$(curl -sS -o /dev/null -w '%{http_code}' -H "Cookie: $cookie" "$api/sessions/current")
  if [[ "$code" != "$1" ]]; then
    echo "Expected session HTTP $1, got $code" >&2
    exit 1
  fi
}
add() {
  curl -fsS "${headers[@]}" -H "Cookie: $cookie" -d \
    '{"name":"Pilot","scheme":"https","host":"'"$1"'.example.test","port":7443,"folderId":"","tags":[],"note":""}' \
    "$api/entries" >/dev/null
}
snapshot() {
  curl -fsS -H "Cookie: $cookie" "$api/snapshot"
}

start "$previous" "$data"
login
session 200
add before
original=$(snapshot)
[[ "$original" == *'"host":"before.example.test"'* ]]
docker exec "$container" /server backup /data/before.db
stop

if [[ ${3:-} == --transition ]]; then
  transition=$(docker volume create)
  docker run --rm --network none "${options[@]}" -v "$transition:/data" -v "$data:/old:ro" \
    "$candidate" transition /old/before.db
  start "$candidate" "$transition"
  session 401
  login
  session 200
  [[ "$(snapshot)" == "$original" ]] || { echo "Book changed during transition" >&2; exit 1; }
  docker exec "$container" /server backup /data/latest.db
  stop
  rollback=$(docker volume create)
  docker run --rm --network none "${options[@]}" -v "$rollback:/data" -v "$data:/old:ro" \
    -v "$transition:/new:ro" "$candidate" rollback /old/before.db /new/latest.db
  start "$previous" "$rollback"
  session 401
  login
  session 200
  [[ "$(snapshot)" == "$original" ]] || { echo "Book changed during rollback" >&2; exit 1; }
  echo "Isolated transition and rollback on fresh volumes, book and revoked sessions OK"
  exit 0
fi

start "$candidate" "$data"
session 200
[[ "$(snapshot)" == "$original" ]] || { echo "Book changed during migration" >&2; exit 1; }
curl -fsS -H "Cookie: $cookie" "$api/capabilities" | grep -q '"managedAccess":1'
add after
stop
start "$candidate" "$data"
session 200
updated=$(snapshot)
[[ "$updated" == *'"host":"before.example.test"'* && "$updated" == *'"host":"after.example.test"'* ]]
stop
echo "Migration and restart OK"

rollback=$(docker volume create)
docker run --rm "${options[@]}" -v "$rollback:/data" -v "$data:/snapshots:ro" "$previous" restore /snapshots/before.db
start "$previous" "$rollback"
session 401
login
session 200
[[ "$(snapshot)" == "$original" ]] || { echo "Rollback book mismatch" >&2; exit 1; }
echo "Rollback to previous image, book and revoked session OK"
