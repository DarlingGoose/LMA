#!/bin/sh
set -eu

VERSION="${VERSION:-dev}"
COMMIT="${COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo none)}"
BUILD_DATE="${BUILD_DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
OUT_DIR="${OUT_DIR:-dist}"

mkdir -p "$OUT_DIR"

LDFLAGS="-s -w -X github.com/DarlingGoose/lma/cmd.Version=${VERSION} -X github.com/DarlingGoose/lma/cmd.Commit=${COMMIT} -X github.com/DarlingGoose/lma/cmd.BuildDate=${BUILD_DATE} -X github.com/DarlingGoose/lma/internal/buildinfo.Version=${VERSION} -X github.com/DarlingGoose/lma/internal/buildinfo.Commit=${COMMIT} -X github.com/DarlingGoose/lma/internal/buildinfo.BuildDate=${BUILD_DATE}"

TARGETS="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"

for target in $TARGETS; do
  GOOS="${target%/*}"
  GOARCH="${target#*/}"
  EXT=""
  if [ "$GOOS" = "windows" ]; then
    EXT=".exe"
  fi
  BIN="${OUT_DIR}/lma_${GOOS}_${GOARCH}${EXT}"
  echo "Building ${BIN}..."
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath -ldflags "$LDFLAGS" -o "$BIN" .
done

(
  cd "$OUT_DIR"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum lma_* > SHA256SUMS
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 lma_* > SHA256SUMS
  fi
)

echo "Release binaries built in ${OUT_DIR}"
