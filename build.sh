#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")" && pwd)"
DIST_DIR="$ROOT_DIR/dist"
FBINK_REF="f562bc15a606524694a6d885bed5d83d03c7eb23"
MUPDF_VERSION="1.24.10-r0"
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
  docker.io/library/golang:1.23.12-alpine \
  sh -c '
    set -e
    apk add --no-cache ca-certificates >/dev/null
    cp -f /etc/ssl/certs/ca-certificates.crt /src/cacerts.pem
    CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o /out/bookorbit/bin/bookorbitd .
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /out/bookorbitd-host .
  '

echo "==> 2. Extracting isolated ARMv7 mutool bundle (for Kindle PDF rendering)..."
if [ ! -f "$DIST_DIR/bookorbit/bin/mupdf/mutool" ] || ! grep -Fqx "mupdf-tools-$MUPDF_VERSION" "$DIST_DIR/bookorbit/bin/mupdf/alpine-packages.txt" 2>/dev/null; then
  rm -rf "$DIST_DIR/bookorbit/bin/mupdf"
  mkdir -p "$DIST_DIR/bookorbit/bin/mupdf"
  "$CONTAINER_CMD" run --rm --platform linux/arm/v7 \
    -v "$DIST_DIR/bookorbit/bin/mupdf:/out:Z" \
    -e "MUPDF_VERSION=$MUPDF_VERSION" \
    docker.io/library/alpine:3.21 \
    sh -c '
      set -e
      apk add --no-cache "mupdf-tools=$MUPDF_VERSION" >/dev/null
      cp -L /usr/bin/mutool /out/mutool
      cp -L /lib/ld-musl-armhf.so.1 /out/ld-musl-armhf.so.1
      for lib in $(ldd /usr/bin/mutool | awk "/=>/ {print \$3}" | sort -u); do
        cp -L "$lib" "/out/$(basename "$lib")"
      done
      chmod +x /out/mutool /out/ld-musl-armhf.so.1
      { cat /etc/alpine-release; apk info -v | sort; } > /out/alpine-packages.txt
    '
fi

echo "==> 2b. Building static ARMv7 fbink (for Kindle lockscreen book covers)..."
if [ ! -f "$DIST_DIR/bookorbit/bin/fbink" ] || [ "$(cat "$DIST_DIR/bookorbit/bin/fbink.revision" 2>/dev/null || true)" != "$FBINK_REF" ]; then
  FBINK_TMP="$(mktemp -d)"
  trap 'rm -rf "$FBINK_TMP"' EXIT
  git -C "$FBINK_TMP" init -q
  git -C "$FBINK_TMP" fetch -q --depth 1 https://github.com/NiLuJe/FBInk.git "$FBINK_REF"
  git -C "$FBINK_TMP" checkout -q --detach FETCH_HEAD
  git -C "$FBINK_TMP" submodule update --init --depth 1 font8x8 stb cutef8 qimagescale >/dev/null 2>&1
  "$CONTAINER_CMD" run --rm \
    -v "$FBINK_TMP:/src:Z" \
    -v "$DIST_DIR/bookorbit/bin:/out:Z" \
    docker.io/library/debian:bookworm-slim \
    sh -c '
      set -e
      apt-get update -qq && apt-get install -y -qq gcc-arm-linux-gnueabihf libc6-dev-armhf-cross libi2c-dev >/dev/null
      cd /src
      arm-linux-gnueabihf-gcc -O2 -static -std=gnu11 \
        -DFBINK_FOR_KINDLE -DFBINK_MINIMAL -DFBINK_WITH_DRAW -DFBINK_WITH_BITMAP -DFBINK_WITH_IMAGE \
        -DFBINK_VERSION=\"1.25.0\" \
        fbink.c fbink_cmd.c cutef8/utf8.c cutef8/dfa.c qimagescale/qimagescale.c \
        -lm -o /out/fbink
      arm-linux-gnueabihf-strip /out/fbink
    '
  printf '%s\n' "$FBINK_REF" > "$DIST_DIR/bookorbit/bin/fbink.revision"
  rm -rf "$FBINK_TMP"
  trap - EXIT
fi

echo "==> 3. Copying UI files..."
rm -rf "$DIST_DIR/bookorbit/ui"
cp -r "$ROOT_DIR/ui" "$DIST_DIR/bookorbit/ui"
python3 - "$ROOT_DIR/ui" <<'PY_UI_VERSION' > "$DIST_DIR/bookorbit/ui/.version"
import hashlib
from pathlib import Path
import sys

root = Path(sys.argv[1])
digest = hashlib.sha256()
for file in sorted(p for p in root.rglob("*") if p.is_file()):
    digest.update(file.relative_to(root).as_posix().encode("utf-8"))
    digest.update(b"\0")
    digest.update(hashlib.sha256(file.read_bytes()).digest())
print(digest.hexdigest())
PY_UI_VERSION

echo "==> 4. Generating Kindle scriptlet BookOrbit.sh..."
python3 "$ROOT_DIR/kindle/make_scriptlet.py" "$DIST_DIR/BookOrbit.sh"

echo "==> Build complete!"
ls -lh "$DIST_DIR/BookOrbit.sh" "$DIST_DIR/bookorbit/bin/bookorbitd" "$DIST_DIR/bookorbitd-host"
du -sh "$DIST_DIR/bookorbit/bin/mupdf" "$DIST_DIR/bookorbit"
python3 "$ROOT_DIR/kindle/package_update.py"
