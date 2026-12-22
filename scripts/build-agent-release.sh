#!/usr/bin/env bash
# Build signed-checksum agent release binaries for linux/amd64 + linux/arm64.
#
#   VERSION=v0.6.0 scripts/build-agent-release.sh
#
# Output: dist/zone-agent-linux-amd64, dist/zone-agent-linux-arm64,
#         dist/sha256sums.txt
# The GitHub release workflow runs this on version tags; the install
# script downloads these asset names from the release.
set -euo pipefail

cd "$(dirname "$0")/.."
VERSION="${VERSION:-${1:-dev}}"
GO="${GO:-go}"
OUT="${OUT:-dist}"
mkdir -p "$OUT"

for arch in amd64 arm64; do
  echo "building zone-agent $VERSION linux/$arch"
  (cd apps/agent && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" "$GO" build \
    -trimpath -ldflags="-s -w -X main.Version=$VERSION" \
    -o "../../$OUT/zone-agent-linux-$arch" ./cmd/agent)
done

(cd "$OUT" && sha256sum zone-agent-linux-amd64 zone-agent-linux-arm64 > sha256sums.txt)
echo "release assets in $OUT/:"
ls -l "$OUT"
cat "$OUT/sha256sums.txt"
