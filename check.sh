#!/bin/sh
# Every check CI runs, except the search for secrets.
set -eu
cd "$(dirname "$0")"
bad=$(gofmt -l .)
[ -z "$bad" ] || { echo "not formatted: $bad"; exit 1; }
go vet ./...
go test -race -timeout 120s ./...
(cd web && node --test)
./build.sh
for f in build.sh check.sh deploy/openwrt/files/etc/init.d/warden deploy/openwrt/files/etc/uci-defaults/60-warden; do sh -n "$f"; done
