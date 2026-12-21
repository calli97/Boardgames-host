#!/usr/bin/env bash
# Compila el front (web/) a web/dist, que Go embebe. dist/ se commitea para
# que `go build` funcione sin Node.
set -euo pipefail
cd "$(dirname "$0")/../web"
[[ -d node_modules ]] || npm ci
npm test
npm run build
echo "front listo en web/dist"
