#!/usr/bin/env bash
# Prueba install.sh contra un release falso servido en localhost.
set -euo pipefail
cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
cleanup() { [[ -n "${SRV:-}" ]] && kill "$SRV" 2>/dev/null; rm -rf "$WORK"; }
trap cleanup EXIT
case "$(uname -m)" in x86_64) ARCH=amd64 ;; aarch64) ARCH=arm64 ;; *) echo "arch no soportada"; exit 1 ;; esac

mkdir -p "$WORK/srv/dl/v9.9.9" "$WORK/srv/api/repos/x/y/releases"
VERSION=v9.9.9 bash scripts/build.sh >/dev/null
cp bin/bgh "$WORK/srv/dl/v9.9.9/bgh-linux-$ARCH"
(cd "$WORK/srv/dl/v9.9.9" && sha256sum "bgh-linux-$ARCH" > SHA256SUMS)
echo '{"tag_name": "v9.9.9", "name": "v9.9.9"}' > "$WORK/srv/api/repos/x/y/releases/latest"
PORT=$((20000 + RANDOM % 20000))
python3 -m http.server "$PORT" --bind 127.0.0.1 --directory "$WORK/srv" >/dev/null 2>&1 &
SRV=$!
for _ in $(seq 50); do curl -fs "http://127.0.0.1:$PORT/" >/dev/null && break; sleep 0.1; done

run() {
  env HOME="$WORK/home" PATH="/usr/bin:/bin" BGH_REPO=x/y BGH_API="http://127.0.0.1:$PORT/api" \
    BGH_DOWNLOAD_BASE="http://127.0.0.1:$PORT/dl" sh install.sh "$@"
}

# 1. Última versión, en ~/.local/bin.
out="$(run)"
grep -q v9.9.9 <<<"$("$WORK/home/.local/bin/bgh" version)"
grep -q "no está en tu PATH" <<<"$out"
grep -q "bgh init" <<<"$out"
echo "ok: instala la última versión en ~/.local/bin"
grep -q "bgh update" <<<"$(run)"
echo "ok: al reinstalar explica bgh update"

# 2. Carpeta y versión explícitas.
run --dir "$WORK/otro" --version v9.9.9 >/dev/null
grep -q v9.9.9 <<<"$("$WORK/otro/bgh" version)"
echo "ok: --dir y --version"

# 3. Suma que no coincide: falla y no instala.
echo "0000000000000000000000000000000000000000000000000000000000000000  bgh-linux-$ARCH" > "$WORK/srv/dl/v9.9.9/SHA256SUMS"
if run --dir "$WORK/malo" >/dev/null 2>"$WORK/err"; then echo "debería fallar con la suma mal"; exit 1; fi
grep -q "no coincide" "$WORK/err"
[[ ! -e "$WORK/malo/bgh" ]]
echo "ok: rechaza una suma SHA-256 distinta"

# 4. Versión inexistente.
if run --dir "$WORK/malo" --version v0.0.0 >/dev/null 2>"$WORK/err"; then echo "debería fallar"; exit 1; fi
grep -q "no se pudo bajar" "$WORK/err"
echo "ok: versión inexistente"
