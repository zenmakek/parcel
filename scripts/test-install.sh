#!/bin/bash
# Tests install.sh on Linux or macOS against fake releases on this machine,
# built with build-all.sh. CI runs it.
set -euo pipefail

cd "$(dirname "$0")/.."
work="$(mktemp -d "${TMPDIR:-/tmp}/parcel-install-test.XXXXXX")"
trap 'rm -rf "$work"' EXIT

binary="parcel-$(go env GOOS)-$(go env GOARCH)"
releases="$work/releases"

fail() { echo "FAIL: $*" >&2; exit 1; }

# release makes releases/<version> holding this platform's binary, built as
# that version, and checksums.txt
release() {
    mkdir -p "$releases/$1"
    CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$1" -o "$releases/$1/$binary" ./client
    (cd "$releases/$1" && { sha256sum "$binary" 2>/dev/null || shasum -a 256 "$binary"; } > checksums.txt)
}

# run installs into $work/bin and saves the output in $work/out
run() {
    PARCEL_API_URL="file://$work/api" PARCEL_DOWNLOAD_URL="file://$releases" \
        PARCEL_INSTALL_DIR="$work/bin" bash scripts/install.sh "$@" > "$work/out" 2>&1
}

installed() {
    [ "$("$work/bin/parcel" --version)" = "Parcel $1" ] ||
        fail "expected Parcel $1, got: $("$work/bin/parcel" --version)"
}

echo "--- the latest release, built by build-all.sh"
VERSION=v9.9.9 OUT="$releases/v9.9.9" scripts/build-all.sh
mkdir -p "$work/api/releases"
printf '{\n  "tag_name": "v9.9.9",\n  "prerelease": false\n}\n' > "$work/api/releases/latest"
run || { cat "$work/out"; fail "installing the latest release"; }
installed v9.9.9
grep -q "not in your PATH" "$work/out" || fail "no PATH hint"

echo "--- a chosen version, with and without the v"
release v9.9.8
run v9.9.8 || { cat "$work/out"; fail "installing v9.9.8"; }
installed v9.9.8
run 9.9.9 || { cat "$work/out"; fail "installing 9.9.9"; }
installed v9.9.9

echo "--- a corrupted download is refused"
release v9.9.7
echo extra >> "$releases/v9.9.7/$binary"
if run v9.9.7; then fail "installed a corrupted download"; fi
grep -q "doesn't match its checksum" "$work/out" || { cat "$work/out"; fail "wrong message"; }
installed v9.9.9

echo "--- a release without checksums is refused, unless it's from before v2.1.0"
release v9.9.6
rm "$releases/v9.9.6/checksums.txt"
if run v9.9.6; then fail "installed without checksums"; fi
installed v9.9.9
release v2.0.0
rm "$releases/v2.0.0/checksums.txt"
run v2.0.0 || { cat "$work/out"; fail "installing v2.0.0"; }
installed v2.0.0

echo "--- a missing version and a bad one"
if run v0.0.1; then fail "installed a missing version"; fi
if run latest; then fail "accepted a bad version"; fi
installed v2.0.0

echo "PASS"
