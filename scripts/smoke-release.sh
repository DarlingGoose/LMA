#!/usr/bin/env sh
set -eu

echo "==> 1. Running Go tests (including two-pod MariaDB integration tests)"
go test -count=1 ./...

echo "==> 2. Running go vet and license/scaffold checks"
go vet ./...
sh scripts/check-license.sh

echo "==> 3. Running Nuxt UI typecheck, production build, and theme parity checks"
(cd ui && npm run typecheck && npm run build && node tests/verify-themes.mjs)

echo "==> 4. Building cross-platform CLI release binaries & SHA256SUMS"
OUT_DIR=/tmp/opencode/lma-release-smoke sh scripts/build-release.sh
ls -la /tmp/opencode/lma-release-smoke

echo "==> All release smoke gates passed!"
