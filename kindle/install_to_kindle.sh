#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
DIST_DIR="$ROOT_DIR/dist"

detect_kindle_mount() {
  if [ -n "${1:-}" ]; then
    echo "$1"
    return
  fi
  for candidate in \
    "/run/media/${USER:-root}/Kindle" \
    "/media/${USER:-root}/Kindle" \
    "/mnt/kindle" \
    "/Volumes/Kindle"; do
    if [ -d "$candidate/documents" ]; then
      echo "$candidate"
      return
    fi
  done
  echo ""
}

KINDLE_MOUNT="$(detect_kindle_mount "${1:-}")"

if [ -z "$KINDLE_MOUNT" ] || [ ! -d "$KINDLE_MOUNT/documents" ]; then
  echo "ERROR: Kindle mount not found."
  echo "Usage: $0 /path/to/Kindle"
  exit 1
fi

if [ ! -f "$DIST_DIR/BookOrbit.sh" ] || [ ! -f "$DIST_DIR/bookorbit/bin/bookorbitd" ]; then
  echo "ERROR: Run ./build.sh first."
  exit 1
fi

echo "==> Installing BookOrbit for Kindle to $KINDLE_MOUNT ..."
mkdir -p "$KINDLE_MOUNT/bookorbit/bin" "$KINDLE_MOUNT/bookorbit/ui" "$KINDLE_MOUNT/bookorbit/books" "$KINDLE_MOUNT/bookorbit/covers"

cp -f "$DIST_DIR/bookorbit/bin/bookorbitd" "$KINDLE_MOUNT/bookorbit/bin/bookorbitd"
if [ -f "$DIST_DIR/bookorbit/bin/fbink" ]; then
  cp -f "$DIST_DIR/bookorbit/bin/fbink" "$KINDLE_MOUNT/bookorbit/bin/fbink"
fi

if [ ! -f "$KINDLE_MOUNT/bookorbit/bin/mupdf/mutool" ] || [ ! -f "$KINDLE_MOUNT/bookorbit/bin/mupdf/ld-musl-armhf.so.1" ]; then
  rm -rf "$KINDLE_MOUNT/bookorbit/bin/mupdf"
  cp -r "$DIST_DIR/bookorbit/bin/mupdf" "$KINDLE_MOUNT/bookorbit/bin/mupdf"
fi

rm -rf "$KINDLE_MOUNT/bookorbit/ui"
cp -r "$DIST_DIR/bookorbit/ui" "$KINDLE_MOUNT/bookorbit/ui"

cp -f "$DIST_DIR/BookOrbit.sh" "$KINDLE_MOUNT/documents/BookOrbit.sh"

# Create default config.json only if it doesn't already exist (preserves user credentials!)
if [ ! -f "$KINDLE_MOUNT/bookorbit/config.json" ]; then
  cat > "$KINDLE_MOUNT/bookorbit/config.json" <<'JSON'
{
  "serverUrl": "",
  "authMode": "password",
  "apiKey": "",
  "username": "",
  "accessToken": "",
  "refreshToken": "",
  "deviceLabel": "Kindle",
  "reader": {
    "fontFamily": "serif",
    "fontSize": 40,
    "lineHeight": 1.58,
    "marginX": 56,
    "marginY": 40,
    "pdfCrop": true,
    "pdfDpi": 170,
    "pdfZoom": 100,
    "viewMode": "grid"
  }
}
JSON
fi

sync
echo "==> Installation complete!"
echo "    - Launcher: $KINDLE_MOUNT/documents/BookOrbit.sh"
echo "    - Config:   $KINDLE_MOUNT/bookorbit/config.json"
echo "    Safely eject your Kindle and tap 'BookOrbit' in your Kindle library."
