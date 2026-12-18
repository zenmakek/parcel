#!/bin/bash
# Tests install-server.sh on a throwaway Linux machine with systemd: a first
# install, an update, and a broken update that must be rolled back. CI runs
# it. Don't run it on a real server.
set -euo pipefail

cd "$(dirname "$0")/.."
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fail() {
    echo "FAIL: $*" >&2
    sudo journalctl -u parcel-relay -n 30 --no-pager >&2 || true
    exit 1
}

build() { CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$1" -o "$work/$1" ./server; }
install_server() { sudo bash scripts/install-server.sh "$1" scripts/parcel-relay.service; }
version() { "$1" --version; }

# answering reports whether the tracker and relay accept connections
answering() {
    timeout 2 bash -c '</dev/tcp/127.0.0.1/9090' && timeout 2 bash -c '</dev/tcp/127.0.0.1/8080'
}

build test-1
build test-2
printf '#!/bin/sh\nexit 1\n' > "$work/broken"
chmod +x "$work/broken"

echo "--- first install"
install_server "$work/test-1" || fail "first install"
[ "$(version /opt/parcel/parcel-server)" = "parcel-server test-1" ] || fail "test-1 isn't installed"
user="$(ps -o user= -p "$(systemctl show -p MainPID --value parcel-relay)")"
[ "$user" != root ] || fail "the service runs as root"
answering || fail "the server doesn't accept connections"

echo "--- update"
install_server "$work/test-2" || fail "update"
[ "$(version /opt/parcel/parcel-server)" = "parcel-server test-2" ] || fail "test-2 isn't installed"
[ "$(version /opt/parcel/parcel-server.prev)" = "parcel-server test-1" ] || fail "test-1 wasn't kept"

echo "--- a broken update is rolled back"
if install_server "$work/broken"; then fail "the broken update was accepted"; fi
[ "$(version /opt/parcel/parcel-server)" = "parcel-server test-2" ] || fail "test-2 wasn't restored"
systemctl is-active --quiet parcel-relay || fail "the service isn't running after the rollback"
answering || fail "the restored server doesn't accept connections"

echo "PASS"
