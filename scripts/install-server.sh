#!/bin/bash
# Installs parcel-server as the parcel-relay service, keeping the running
# version as parcel-server.prev. If the new version doesn't stay up, it puts
# the previous one back and exits with an error. deploy.sh runs this on the
# server; CI runs it on a throwaway machine.
#
# Usage: install-server.sh <parcel-server binary> <parcel-relay.service>
set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
    exec sudo bash "$0" "$@"
fi
if [ $# -ne 2 ]; then
    echo "usage: $0 <parcel-server binary> <parcel-relay.service>" >&2
    exit 2
fi
binary="$1"
unit="$2"

dir=/opt/parcel
unit_path=/etc/systemd/system/parcel-relay.service

say() { echo "[install] $*"; }

# serving reports whether process $1 listens on the relay and tracker ports.
serving() {
    local port
    for port in 8080 9090; do
        [[ "$(ss -Hltnp "sport = :$port")" == *"pid=$1,"* ]] || return 1
    done
}

# healthy waits up to 15 seconds for the service to listen, then checks the
# same process is still serving 3 seconds later.
healthy() {
    local pid
    for _ in $(seq 30); do
        sleep 0.5
        pid="$(systemctl show -p MainPID --value parcel-relay)"
        if [ "$pid" != 0 ] && serving "$pid"; then
            sleep 3
            [ "$(systemctl show -p MainPID --value parcel-relay)" = "$pid" ] && serving "$pid"
            return
        fi
    done
    return 1
}

start() {
    systemctl daemon-reload
    systemctl enable --quiet parcel-relay
    systemctl restart parcel-relay
    healthy
}

# place copies a binary in, renaming over the old one so a running copy is
# never written to
place() {
    install -m 755 "$1" "$dir/parcel-server.new"
    mv -f "$dir/parcel-server.new" "$dir/parcel-server"
}

mkdir -p "$dir"
had_previous=false
if [ -e "$dir/parcel-server" ]; then
    cp -p "$dir/parcel-server" "$dir/parcel-server.prev"
    had_previous=true
fi
if [ -e "$unit_path" ]; then
    cp -p "$unit_path" "$dir/parcel-relay.service.prev"
fi

say "installing the new version"
place "$binary"
install -m 644 "$unit" "$unit_path"

if command -v ufw >/dev/null 2>&1; then
    for rule in 8080/tcp 9090/tcp 3478/tcp; do
        ufw allow "$rule" >/dev/null
    done
fi

if start; then
    say "parcel-relay is running and listening on ports 8080 and 9090"
    exit 0
fi

say "the new version didn't stay up. Its last log lines:"
journalctl -u parcel-relay -n 20 --no-pager || true

if [ "$had_previous" = false ]; then
    say "there's no previous version to go back to"
    exit 1
fi

say "restoring the previous version"
place "$dir/parcel-server.prev"
if [ -e "$dir/parcel-relay.service.prev" ]; then
    install -m 644 "$dir/parcel-relay.service.prev" "$unit_path"
fi
if start; then
    say "the previous version is running again"
else
    say "the previous version didn't start either. See: journalctl -u parcel-relay"
fi
exit 1
