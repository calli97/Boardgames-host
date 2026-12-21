#!/usr/bin/env bash
# Compila bgh. Uso: scripts/build.sh [all]
#   sin argumentos: bin/bgh para esta máquina
#   all:            bin/bgh-linux-amd64 y bin/bgh-linux-arm64 (D-20)
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
LDFLAGS="-s -w -X github.com/calli97/Boardgames-host/internal/version.Version=${VERSION}"
export CGO_ENABLED=0
if [[ "${1:-}" == "all" ]]; then
  for arch in amd64 arm64; do
    GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "bin/bgh-linux-$arch" ./cmd/bgh
  done
else
  go build -trimpath -ldflags "$LDFLAGS" -o bin/bgh ./cmd/bgh
fi
