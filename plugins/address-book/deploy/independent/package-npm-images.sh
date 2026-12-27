#!/usr/bin/env bash
# Build on the maintainer's machine. The VPS only needs Docker and its existing .env.
set -euo pipefail
input=${1:?pass the verified server tar.gz}
out=$(cd "$(dirname "$input")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tar -xzf "$input" -C "$tmp"
cd "$tmp/tailremote-independent"
export DOCKER_DEFAULT_PLATFORM=linux/amd64
unset COMPOSE_FILE COMPOSE_PROJECT_NAME
docker compose --env-file /dev/null -f compose.yaml -f compose.npm.yaml --profile tools \
    config --no-interpolate --no-normalize --no-path-resolution --format json >config.json
# JSON is valid YAML. Preserve the variable references, including the port range.
python3 - <<'PY'
import json, hashlib, pathlib
p = pathlib.Path
cfg = json.loads(p("config.json").read_text())
cfg = {k:cfg[k] for k in ("name","services","networks","volumes")}
services = cfg["services"]
assert set(services) == {"init","server","caddy","coturn","export","check"}
gateway = services["caddy"]
assert not gateway.get("ports") and gateway.pop("volumes")[0]["source"].endswith("Caddyfile.npm")
p("gateway").mkdir()
p("gateway/Dockerfile").write_text("FROM "+gateway["image"]+"\nCOPY Caddyfile.npm /etc/caddy/Caddyfile\n")
p("gateway/Caddyfile.npm").write_bytes(p("Caddyfile.npm").read_bytes())
digest = hashlib.sha256()
for path in sorted(p(".").rglob("*")):
    if path.is_file() and path.parts[0] in ("gateway","runtime","config.json"):
        digest.update(path.read_bytes())
tag = "npm77-"+digest.hexdigest()[:12]
build = {}
for name, service in services.items():
    service["image"] = f"tailremote-local/{name}:{tag}"
    service["platform"] = "linux/amd64"
    service["pull_policy"] = "never"
    build[name] = {"image":service["image"], "platform":service["platform"],
                   "build":service.pop("build") if name != "caddy" else {"context":"./gateway"}}
p("images.json").write_text(json.dumps({"services":build}))
p("compose.pilot.yaml").write_text(json.dumps(cfg,indent=2)+"\n")
PY
build=(docker compose --env-file /dev/null -p trbook-offline -f images.json)
"${build[@]}" build
images=()
while IFS= read -r image; do
    [[ $(docker image inspect "$image" --format '{{.Os}}/{{.Architecture}}') == linux/amd64 ]]
    images+=("$image")
done < <("${build[@]}" config --images)
[[ ${#images[@]} == 6 ]]
docker image save -o tailremote-images.tar "${images[@]}"
file=tailremote-npm-amd64.tar.gz
COPYFILE_DISABLE=1 tar --format=ustar -czf "$tmp/$file" compose.pilot.yaml tailremote-images.tar
mv "$tmp/$file" "$out/$file"
cd "$out"
if command -v sha256sum >/dev/null; then sha256sum "$file"; else shasum -a 256 "$file"; fi
