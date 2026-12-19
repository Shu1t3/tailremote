#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cat >"$tmp/main.swift" <<'SWIFT'
import Foundation
FileHandle.standardOutput.write(ManagedViewer.loginPage)
SWIFT
swiftc ../macos/HostPlugin/Sources/TailAddressBook/*.swift "$tmp/main.swift" -o "$tmp/viewer"
"$tmp/viewer" >"$tmp/login.html"
cd ../server
TAILREMOTE_BROWSER_TEST=1 TAILREMOTE_MANAGED_HTML="$tmp/login.html" go test -timeout 120s -count=1 -run '^TestPortalBrowser$' -v
