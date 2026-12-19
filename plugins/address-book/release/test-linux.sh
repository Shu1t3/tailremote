#!/bin/sh
# Exercise real package binaries and a simulated systemd user unit in Docker.
set -eu
[ -f /.dockerenv ] && [ "$#" = 1 ] && [ -f "$1" ] || exit 2
archive=$(realpath "$1")
HOME=$(mktemp -d)
export HOME
export XDG_CONFIG_HOME=$HOME/config XDG_RUNTIME_DIR=$HOME PATH=$HOME:/usr/bin:/bin
cd "$HOME"
tar xzf "$archive"
mv tailremote-book-linux-* current
cp current/apply-linux.sh current/trbook-update .
mkdir state
printf 1 > state/sequence
apply_package() {
    if [ -n "${TRBOOK_PILOT_URL:-}" ]; then
        ./trbook-update apply "$TRBOOK_PILOT_URL" "$TRBOOK_PILOT_PUBLIC" "$HOME/state" "$HOME/current"
    else
        ./apply-linux.sh "$archive" "$HOME/current"
    fi
}
cat >systemctl <<'SH'
#!/bin/sh
set -eu
[ "$1" = --user ] && [ "$3" = tailremote-host.service ]
cd "$HOME"
case "$2" in
  show) cat pid ;;
  start)
    if [ -e reject ] && [ ! -e current/previous ]; then exit 1; fi
    "$HOME/current/tailremote" up --no-serve >>host.log 2>&1 &
    echo $! > pid
    sleep .5 ;;
  stop)
    pid=$(cat pid)
    if [ "$pid" -gt 0 ] && [ "$(readlink /proc/"$pid"/exe)" = "$HOME/current/tailremote-host" ]; then
        kill "$pid"
        sleep 1
    fi
    echo 0 > pid ;;
  *) exit 1 ;;
esac
SH
chmod +x systemctl
trap '"$HOME/systemctl" --user stop tailremote-host.service; rm -rf "$HOME"' EXIT
mkdir -p config/tailremote/address-book-host
touch config/tailremote/address-book-host/managed current/previous
systemctl --user start tailremote-host.service
touch reject
if apply_package 2>error; then exit 1; fi
grep -q 'CalledProcessError' error
test -e current/previous
test -e config/tailremote/local.key
test "$(cat state/sequence)" = 1
rm reject
apply_package
if [ -n "${TRBOOK_PILOT_URL:-}" ]; then
    test "$(cat state/sequence)" = 2
    apply_package | grep -q 'Up to date 2'
fi
test ! -e current/previous
test -e config/tailremote/address-book-host/managed
test -e config/tailremote/local.key
echo 'Linux package exchange and rollback OK'
