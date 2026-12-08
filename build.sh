#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")" && pwd)"
DIST_DIR="$ROOT_DIR/dist"
mkdir -p "$DIST_DIR/bookorbit/bin" "$DIST_DIR/bookorbit/ui"

if command -v podman >/dev/null 2>&1; then
  CONTAINER_CMD="podman"
elif command -v docker >/dev/null 2>&1; then
  CONTAINER_CMD="docker"
else
  echo "ERROR: Please install podman or docker to cross-compile for Kindle ARMv7."
  exit 1
fi

echo "==> 1. Building bookorbitd (ARMv7 static for Kindle 5.16.3+ + host binary) using $CONTAINER_CMD..."
"$CONTAINER_CMD" run --rm \
  -v "$ROOT_DIR/backend:/src:Z" \
  -v "$DIST_DIR:/out:Z" \
  -w /src \
  docker.io/library/golang:1.23-alpine \
  sh -c '
    set -e
    apk add --no-cache ca-certificates >/dev/null
    cp -f /etc/ssl/certs/ca-certificates.crt /src/cacerts.pem
    CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o /out/bookorbit/bin/bookorbitd .
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /out/bookorbitd-host .
  '

echo "==> 2. Extracting isolated ARMv7 mutool bundle (for Kindle PDF rendering)..."
if [ ! -f "$DIST_DIR/bookorbit/bin/mupdf/mutool" ]; then
  mkdir -p "$DIST_DIR/bookorbit/bin/mupdf"
  "$CONTAINER_CMD" run --rm --platform linux/arm/v7 \
    -v "$DIST_DIR/bookorbit/bin/mupdf:/out:Z" \
    docker.io/library/alpine:3.21 \
    sh -c '
      set -e
      apk add --no-cache mupdf-tools >/dev/null
      cp -L /usr/bin/mutool /out/mutool
      cp -L /lib/ld-musl-armhf.so.1 /out/ld-musl-armhf.so.1
      for lib in $(ldd /usr/bin/mutool | awk "/=>/ {print \$3}" | sort -u); do
        cp -L "$lib" "/out/$(basename "$lib")"
      done
      chmod +x /out/mutool /out/ld-musl-armhf.so.1
    '
fi

echo "==> 3. Copying UI files..."
rm -rf "$DIST_DIR/bookorbit/ui"
cp -r "$ROOT_DIR/ui" "$DIST_DIR/bookorbit/ui"
date +%s > "$DIST_DIR/bookorbit/ui/.version"

echo "==> 4. Generating Kindle scriptlet BookOrbit.sh..."
python3 "$ROOT_DIR/kindle/make_scriptlet.py" "$DIST_DIR/BookOrbit.sh"

echo "==> Build complete!"
ls -lh "$DIST_DIR/BookOrbit.sh" "$DIST_DIR/bookorbit/bin/bookorbitd" "$DIST_DIR/bookorbitd-host"
du -sh "$DIST_DIR/bookorbit/bin/mupdf" "$DIST_DIR/bookorbit"
