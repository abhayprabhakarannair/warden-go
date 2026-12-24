#!/bin/sh
# Builds everything a release has into dist/.
set -eu
cd "$(dirname "$0")"
version=${1:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
(cd web && npm ci --no-audit --no-fund && npm run build) # wardend carries the page
rm -rf dist
mkdir dist
build() { # command, arch, name
	CGO_ENABLED=0 GOOS=linux GOARCH=$2 GOMIPS=softfloat \
		go build -trimpath -ldflags "-s -w -X main.version=$version" -o "dist/$3" "./cmd/$1"
}
build warden mipsle warden-linux-mipsle # MT7621 routers such as the ER605
build warden arm64 warden-linux-arm64
build warden amd64 warden-linux-amd64
build wardend arm64 wardend-linux-arm64
build wardend amd64 wardend-linux-amd64
(cd dist && sha256sum -- * >SHA256SUMS)
