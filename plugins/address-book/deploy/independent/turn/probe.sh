#!/bin/bash
set -euo pipefail
target=${PROBE_HOST:-$TURN_PUBLIC_IP}
if [[ ${1:-} == external ]]; then
    mapfile -t credentials
else
    mapfile -t credentials < <(/auth)
fi
[[ ${#credentials[@]} == 2 && -n ${credentials[0]} && -n ${credentials[1]} ]]
args=(-c -y -n 2 -m 2 -u "${credentials[0]}" -w "${credentials[1]}")
pair() {
    local output
    output=$(timeout 7 turnutils_uclient "${args[@]}" "$@" "$target" 2>&1)
    grep -Eq 'tot_send_msgs=4, tot_recv_msgs=4' <<<"$output"
}
if [[ ${1:-} == health ]]; then
    pair -t -S
    exit
fi
tls=()
if [[ -n ${PROBE_CA:-} ]]; then tls=(-CAfile "$PROBE_CA"); fi
timeout 6 openssl s_client -connect "$target:5349" -servername "$TURN_DOMAIN" \
    -verify_hostname "$TURN_DOMAIN" -verify_return_error "${tls[@]}" </dev/null >/dev/null 2>&1
pair
echo 'TURN UDP transfer OK'
pair -t
echo 'TURN TCP transfer OK'
pair -t -S
echo 'TURN TLS transfer OK'
if output=$(timeout 7 turnutils_uclient -c -y -n 2 -m 2 "$target" 2>&1) ||
        ! grep -Fq 'Cannot complete Allocation' <<<"$output"; then
    echo 'anonymous rejection not confirmed' >&2
    exit 1
fi
echo 'Anonymous TURN rejected'
# RFC 5737 documentation address, forbidden even with valid credentials.
if output=$(timeout 7 turnutils_uclient -c -e 192.0.2.2 -n 1 -m 1 \
        -u "${credentials[0]}" -w "${credentials[1]}" "$target" 2>&1) ||
        ! grep -Fq '403 (Forbidden IP)' <<<"$output"; then
    echo 'TURN peer restriction not confirmed' >&2
    exit 1
fi
echo 'Forbidden TURN peer rejected'
