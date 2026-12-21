#!/usr/bin/env bash
# Copia el protocolo del SDK (../boardgame-sdk/packages/protocol/src) a
# web/src/protocol. Mientras @boardgames/protocol no esté publicado en npm,
# el front usa esta copia; correr esto cada vez que cambie el protocolo.
#   SDK=/otra/ruta/boardgame-sdk scripts/sync-protocol.sh
set -euo pipefail
cd "$(dirname "$0")/.."
SDK="${SDK:-../boardgame-sdk}"
SRC="$SDK/packages/protocol/src"
DST="web/src/protocol"
[[ -d "$SRC" ]] || { echo "no encuentro $SRC (usá SDK=ruta)" >&2; exit 1; }
rev="$(git -C "$SDK" rev-parse --short HEAD 2>/dev/null || echo '?')"
rm -rf "$DST"
mkdir -p "$DST"
for f in "$SRC"/*.ts; do
  case "$f" in *.test.ts) continue ;; esac
  { echo "// Copiado de boardgame-sdk@$rev ($(basename "$f")) por scripts/sync-protocol.sh. No editar acá."
    cat "$f"; } > "$DST/$(basename "$f")"
done
echo "protocolo copiado de $SRC ($rev) a $DST"
