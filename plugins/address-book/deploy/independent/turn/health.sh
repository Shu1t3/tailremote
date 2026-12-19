#!/bin/bash
set -euo pipefail
trap 'rm -f /status/ready' ERR
export PROBE_HOST=10.77.72.12
expected=$(openssl x509 -in /tls/current/turn.crt -noout -fingerprint -sha256 -checkend 0)
actual=$(timeout 3 openssl s_client -connect "$PROBE_HOST:5349" -servername "$TURN_DOMAIN" </dev/null 2>/dev/null |
    openssl x509 -noout -fingerprint -sha256 -checkend 0)
[[ $actual == "$expected" ]]
bash /turn/probe.sh health
date +%s > /status/.ready
mv -f /status/.ready /status/ready
