#!/bin/bash
# Builds the client for every platform, with checksums.txt.
# Usage: VERSION=v2.1.0 ./scripts/build-all.sh    (OUT sets the folder, dist by default)
set -euo pipefail

cd "$(dirname "$0")/.."
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
OUT="${OUT:-dist}"

mkdir -p "$OUT"
rm -f "$OUT"/parcel-* "$OUT/checksums.txt"

echo "[build] Parcel $VERSION"
for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
    os="${platform%/*}"
    arch="${platform#*/}"
    name="parcel-$os-$arch"
    if [ "$os" = windows ]; then
        name="$name.exe"
    fi
    echo "[build] $name"
    # CGO off, so the binaries don't depend on the build machine's libraries
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
        -ldflags "-s -w -X main.version=$VERSION" -o "$OUT/$name" ./client
done

cd "$OUT"
if command -v sha256sum >/dev/null 2>&1; then
    sha256sum parcel-* > checksums.txt
else
    shasum -a 256 parcel-* > checksums.txt
fi
echo "[build] done: binaries and checksums.txt in $OUT/"
