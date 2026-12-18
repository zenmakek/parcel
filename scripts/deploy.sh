#!/bin/bash
# Builds parcel-server, copies it to your server with scp and installs it
# there with install-server.sh, which puts the previous version back if the
# new one doesn't stay up. See docs/deployment.md.
#
# Usage: VPS_IP=1.2.3.4 ./scripts/deploy.sh
set -euo pipefail

VPS_USER="${VPS_USER:-root}"
VPS_IP="${VPS_IP:-}"
VPS_PORT="${VPS_PORT:-22}"

if [ -z "$VPS_IP" ]; then
    echo "Usage: VPS_IP=1.2.3.4 ./scripts/deploy.sh" >&2
    echo "Optional: VPS_USER (default root), VPS_PORT (default 22)" >&2
    exit 1
fi

cd "$(dirname "$0")/.."
version="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT

echo "[deploy] building parcel-server $version for linux/amd64"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
    -ldflags "-s -w -X main.version=$version" -o "$stage/parcel-server" ./server

# Windows checkouts can have CRLF line endings, which bash on the server rejects
tr -d '\r' < scripts/install-server.sh > "$stage/install-server.sh"
tr -d '\r' < scripts/parcel-relay.service > "$stage/parcel-relay.service"

target="$VPS_USER@$VPS_IP"
remote="parcel-deploy-$(date +%s)"
echo "[deploy] copying to $target"
scp -q -P "$VPS_PORT" -r "$stage" "$target:$remote"

echo "[deploy] installing"
if ssh -t -p "$VPS_PORT" "$target" \
    "bash $remote/install-server.sh $remote/parcel-server $remote/parcel-relay.service; s=\$?; rm -rf $remote; exit \$s"; then
    echo "[deploy] done: parcel-server $version is running on $VPS_IP"
else
    echo "[deploy] failed. The server's output above says whether the previous version was restored." >&2
    exit 1
fi
