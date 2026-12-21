#!/bin/sh
# Instala bgh (BoardGames Host) desde los releases de GitHub.
#
#   curl -fsSL https://raw.githubusercontent.com/calli97/Boardgames-host/master/install.sh | sh
#   curl -fsSL .../install.sh | sh -s -- --system          # en /usr/local/bin, con sudo
#   curl -fsSL .../install.sh | sh -s -- --version v0.2.0  # una versión puntual
#
# Variables: BGH_VERSION (tag), BGH_INSTALL_DIR (carpeta destino),
# BGH_REPO (dueño/repo), BGH_DOWNLOAD_BASE y BGH_API (para pruebas).
set -eu

REPO="${BGH_REPO:-calli97/Boardgames-host}"
API="${BGH_API:-https://api.github.com}"
VERSION="${BGH_VERSION:-}"
DEST="${BGH_INSTALL_DIR:-}"
SYSTEM=0

say() { printf '%s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

while [ $# -gt 0 ]; do
  case "$1" in
    --system) SYSTEM=1 ;;
    --version) [ $# -ge 2 ] || die "falta el valor de --version"; VERSION="$2"; shift ;;
    --dir) [ $# -ge 2 ] || die "falta el valor de --dir"; DEST="$2"; shift ;;
    -h|--help) say "uso: install.sh [--system] [--version vX.Y.Z] [--dir CARPETA]"; exit 0 ;;
    *) die "opción desconocida: $1" ;;
  esac
  shift
done

[ "$(uname -s)" = "Linux" ] || die "por ahora bgh solo se publica para Linux"
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "arquitectura $(uname -m) no soportada (hay amd64 y arm64)" ;;
esac

if command -v curl >/dev/null 2>&1; then
  fetch() { curl -fsSL --retry 3 -o "$2" "$1"; }
  fetch_stdout() { curl -fsSL --retry 3 "$1"; }
elif command -v wget >/dev/null 2>&1; then
  fetch() { wget -q -O "$2" "$1"; }
  fetch_stdout() { wget -q -O - "$1"; }
else
  die "hace falta curl o wget"
fi

if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
  die "hace falta sha256sum o shasum para verificar la descarga"
fi

if [ -z "$VERSION" ]; then
  VERSION="$(fetch_stdout "$API/repos/$REPO/releases/latest" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)"
  [ -n "$VERSION" ] || die "no se pudo saber la última versión de $REPO"
fi
BASE="${BGH_DOWNLOAD_BASE:-https://github.com/$REPO/releases/download}/$VERSION"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT INT TERM
say "Bajando bgh $VERSION para linux/$ARCH…"
fetch "$BASE/bgh-linux-$ARCH" "$TMP/bgh" || die "no se pudo bajar $BASE/bgh-linux-$ARCH"
fetch "$BASE/SHA256SUMS" "$TMP/SHA256SUMS" || die "no se pudo bajar $BASE/SHA256SUMS"

WANT="$(awk -v f="bgh-linux-$ARCH" '$2 == f || $2 == "*" f { print $1 }' "$TMP/SHA256SUMS")"
[ -n "$WANT" ] || die "SHA256SUMS no tiene bgh-linux-$ARCH"
GOT="$(sha256 "$TMP/bgh")"
[ "$WANT" = "$GOT" ] || die "la suma SHA-256 no coincide (esperaba $WANT, bajé $GOT): no se instala nada"
chmod 755 "$TMP/bgh"
"$TMP/bgh" version >/dev/null 2>&1 || die "el binario bajado no corre en esta máquina"

SUDO=""
if [ -z "$DEST" ]; then
  if [ "$SYSTEM" = 1 ] || [ "$(id -u)" = 0 ]; then
    DEST=/usr/local/bin
  else
    DEST="$HOME/.local/bin"
  fi
fi
if [ "$(id -u)" != 0 ] && [ "$SYSTEM" = 1 ]; then
  command -v sudo >/dev/null 2>&1 || die "para --system hace falta sudo (o correr como root)"
  SUDO=sudo
  say "Instalando en $DEST (pide la contraseña de sudo)…"
fi
UPDATE=0
[ ! -e "$DEST/bgh" ] || UPDATE=1
$SUDO mkdir -p "$DEST"
$SUDO install -m 755 "$TMP/bgh" "$DEST/bgh"

say ""
say "Listo: $("$DEST/bgh" version) en $DEST/bgh"
case ":$PATH:" in
  *":$DEST:"*) BGH=bgh ;;
  *)
    BGH="$DEST/bgh"
    say "Ojo: $DEST no está en tu PATH. Agregalo con:"
    say "  echo 'export PATH=\"$DEST:\$PATH\"' >> ~/.profile && . ~/.profile"
    ;;
esac
say ""
if [ "$UPDATE" = 1 ]; then
  say "Reemplacé el bgh que ya estaba. Si el host está corriendo, sigue con la versión"
  say "anterior hasta que lo reinicies. La próxima vez usá: $BGH update"
  say "(hace un backup, reinicia el servicio y vuelve atrás si algo falla)."
  exit 0
fi
say "Próximos pasos:"
say "  1. $BGH init            # crea el usuario admin y elige el puerto"
say "  2. $BGH start           # arranca el host y muestra las URLs para entrar"
say "  Opcional: $BGH service install   # para que arranque solo con la máquina"
