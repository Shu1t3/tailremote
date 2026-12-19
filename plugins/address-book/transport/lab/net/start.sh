#!/bin/sh
set -eu
cd "$(dirname "$0")"
: "${LAB_DIR:?Set LAB_DIR to an absolute, disposable directory}"
case "$LAB_DIR" in /*) ;; *) exit 2 ;; esac
docker compose build
mkdir -p "$LAB_DIR/.net"
# Generate a throwaway CA inside a disconnected container. Never trust it on the machine.
docker compose run --rm --user "$(id -u):$(id -g)" --no-deps -T -v "$LAB_DIR/.net:/cert" host sh -eu <<'KEYS'
cd /tmp
openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
  -keyout ca.key -out /cert/ca.crt -days 1 -subj '/CN=TailRemote transport lab CA' \
  -addext basicConstraints=critical,CA:TRUE -addext keyUsage=critical,keyCertSign
openssl req -new -newkey rsa:2048 -nodes -keyout /cert/turn.key -out turn.csr \
  -subj '/CN=turn.tr70.invalid' 2>/dev/null
printf '%s\n' 'subjectAltName=IP:10.77.70.12,DNS:turn.tr70.invalid' \
  'extendedKeyUsage=serverAuth' 'basicConstraints=CA:FALSE' >ext
openssl x509 -req -in turn.csr -CA /cert/ca.crt -CAkey ca.key -set_serial 1 \
  -out /cert/turn.crt -days 1 -extfile ext
chmod 644 /cert/turn.key
KEYS
cp "$LAB_DIR/.net/ca.crt" "$LAB_DIR/bin/"
docker compose up -d --force-recreate
docker compose exec -T browser sh -eu <<'NSS'
# Chromium needs a default route to enumerate host candidates. The bridge stays internal.
ip route replace default via 10.77.70.1 dev eth0
for db in "$HOME/.pki/nssdb" "$HOME/.local/share/pki/nssdb"; do
  mkdir -p "$db"
  certutil -N -d "sql:$db" --empty-password
  certutil -A -d "sql:$db" -n lab -t C,, -i /lab/ca.crt
done
chromium --version
NSS
docker compose exec -T host python3 - <<'TLS'
import ssl,socket,time
for i in range(20):
    try:
        with socket.create_connection(('10.77.70.12',5349),timeout=2) as raw:
            with ssl.create_default_context().wrap_socket(raw,server_hostname='10.77.70.12') as conn:
                print('coturn ready', conn.version())
                break
    except ConnectionRefusedError:
        time.sleep(.25)
else:
    raise SystemExit('TURN TLS not ready')
TLS
