#!/bin/bash
# Isolated C caller, a single Go runtime, no app bundle or signing identity.
set -euo pipefail
cd "$(dirname "$0")"
[[ $(uname -s) == Darwin ]]
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
cp ice.go go.mod go.sum "$out/"
cd "$out"
cat >probe.go <<'GO'
package main

import "C"
import (
    "context"
    "time"
)

//export TRLabGather
func TRLabGather() C.int {
    ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
    defer cancel()
    agent, err := gather(ctx, "local")
    if err != nil { return -1 }
    if err := agent.Close(); err != nil { return -2 }
    return C.int(len(agent.candidates))
}

func main() {}
GO
go build -mod=readonly -trimpath -buildmode=c-archive -o probe.a .
clang -Wall -Werror -o check -x c - -x none probe.a -framework CoreFoundation -framework Security -framework SystemConfiguration <<'C'
#include "probe.h"
int main(void) {
    for (int i = 0; i < 10; ++i)
        if (TRLabGather() <= 0) return 1;
    return 0;
}
C
codesign --force --sign - --options runtime check
codesign --verify --strict --verbose check
./check
wc -c probe.a check
