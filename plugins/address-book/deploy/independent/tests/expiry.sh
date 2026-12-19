#!/bin/bash
set -euo pipefail
mapfile -t pair < <(/auth 10)
expiry=${pair[0]%%:*}
args=(-c -t -S -y -m 2 -u "${pair[0]}" -w "${pair[1]}")
result=$(timeout 30 turnutils_uclient "${args[@]}" -z 1000 -n 15 10.77.72.12 2>&1)
grep -Eq 'tot_send_msgs=30, tot_recv_msgs=30' <<<"$result"
(( $(date +%s) > expiry ))
if result=$(timeout 10 turnutils_uclient "${args[@]}" -n 2 10.77.72.12 2>&1) ||
    ! grep -Fq 'Cannot complete Allocation' <<<"$result"; then
    echo 'expired credential rejection not confirmed' >&2
    exit 1
fi
bash /turn/probe.sh health
echo 'Active transfer across expiry, expired login rejection and new TURN credentials OK'
