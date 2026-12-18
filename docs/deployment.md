# Running your own Parcel server

One binary, `parcel-server`, runs three services:

| Port | Service |
| :--- | :------ |
| 9090/tcp | Tracker: lists who shares which file |
| 8080/tcp | Relay: joins two clients that can't connect directly, and runs v1.0 transfers |
| 3478/tcp | STUN: tells a client its public address. Clients don't use it yet. |

## Requirements

- An Ubuntu 24.04 server. Other Linux systems with systemd should work too.
- SSH access as root, or as a user who can use `sudo`
- On your computer: Go, `ssh` and `scp`. Git Bash on Windows has both.

## Deploy

```bash
VPS_IP=your.server.ip ./scripts/deploy.sh
```

`VPS_USER` (default `root`) and `VPS_PORT` (default `22`) change how it connects.

The script:

1. builds `parcel-server` for Linux, with the version from `git describe`
2. copies it, the service file and `install-server.sh` to the server with `scp`
3. on the server, keeps the running version as `/opt/parcel/parcel-server.prev`, installs the new one and restarts the `parcel-relay` service
4. checks that the service starts, listens on ports 8080 and 9090, and is still running 3 seconds later. If not, it shows the service's last log lines, puts the previous version back and exits with an error.

It also opens the three ports if `ufw` is installed.

The service runs as a user systemd creates for it (`DynamicUser`), with no privileges and a read-only view of the system. The server writes no files.

CI runs `install-server.sh` on a fresh Ubuntu machine on every push: a first install, an update, and a broken update that must be rolled back.

## Check it

```bash
ssh root@your.server.ip
systemctl status parcel-relay
journalctl -u parcel-relay -f
/opt/parcel/parcel-server --version
```

## Go back to the previous version

The deploy script does this by itself when the new version fails to start. To do it by hand:

```bash
ssh root@your.server.ip
cd /opt/parcel
cp parcel-server.prev parcel-server.new && mv parcel-server.new parcel-server
cp parcel-relay.service.prev /etc/systemd/system/parcel-relay.service
systemctl daemon-reload && systemctl restart parcel-relay
```

Copying to a new name and then renaming avoids writing over the running binary.

## Settings

The service file sets these. Change them with `systemctl edit parcel-relay`, which keeps your changes across deploys. The deploy health check expects the default relay and tracker ports.

| Variable | Default | Purpose |
| :------- | :------ | :------ |
| `PARCEL_HOST` | `0.0.0.0` | Address to listen on |
| `PARCEL_PORT` | `8080` | Relay port |
| `PARCEL_TRACKER_PORT` | `9090` | Tracker port |
| `PARCEL_STUN_PORT` | `3478` | STUN port |

## Limits

| Where | Limit |
| :---- | :---- |
| Tracker | 1,000 files per client, 200 clients per file, 100,000 entries, 5,000 open clients |
| Relay | 256 relayed connections, 16 requests per IP, 10 s to connect, closed after 2 minutes idle |
| All services | 128 connections per IP |
| v1.0 transfers | 10 wrong codes per IP per minute |

Relayed transfers pass through the server, so they use its bandwidth. The number of connections is capped, but not the volume, so watch the bandwidth graph.

## Point clients at it

```bash
export PARCEL_RELAY=your.server.ip:8080
parcel
```

The tracker address defaults to the relay's host on port 9090.
