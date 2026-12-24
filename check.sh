#!/bin/sh
# Every check CI runs, except shellcheck, the container and the search for secrets.
# The browser tests use Playwright's Chromium (npx playwright install chromium), or the one $CHROMIUM names.
set -eu
cd "$(dirname "$0")"
bad=$(gofmt -l cmd internal web/embed.go)
[ -z "$bad" ] || { echo "not formatted: $bad"; exit 1; }
go vet ./...
go test -race -timeout 180s ./...
./build.sh
(cd web && npm run check && npm test && npx playwright test)
for f in build.sh check.sh deploy/openwrt/files/etc/init.d/warden deploy/openwrt/files/etc/uci-defaults/60-warden; do sh -n "$f"; done
