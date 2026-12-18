# Parcel

> No accounts. No links. Just a code.

Parcel sends files and folders from one computer to another. Share a file and Parcel gives you a code. Whoever you give the code to pastes it into Parcel and downloads the file from you, encrypted on the way. Nothing is stored on a server.

---

## Install

Linux and macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/zenmakek/parcel/main/scripts/install.sh | bash
```

This installs the latest release into `/usr/local/bin`, asking for your password if that folder needs it, after checking the download against the release's checksums. To pick a version, or a folder of your own:

```bash
curl -fsSL https://raw.githubusercontent.com/zenmakek/parcel/main/scripts/install.sh | bash -s -- v2.1.0
curl -fsSL https://raw.githubusercontent.com/zenmakek/parcel/main/scripts/install.sh | PARCEL_INSTALL_DIR=~/.local/bin bash
```

Windows: download `parcel-windows-amd64.exe` from **[Releases](https://github.com/zenmakek/parcel/releases)** and run it from a terminal such as Windows Terminal.

| Platform | Binary |
| :-------- | :----- |
| Linux (amd64) | `parcel-linux-amd64` |
| Linux (arm64) | `parcel-linux-arm64` |
| macOS (Intel) | `parcel-darwin-amd64` |
| macOS (Apple Silicon) | `parcel-darwin-arm64` |
| Windows | `parcel-windows-amd64.exe` |

Each release also has `checksums.txt`. To check a binary you downloaded yourself, run `sha256sum -c checksums.txt --ignore-missing` in the folder holding both.

---

## Usage

Run `parcel`.

### Send

1. Choose **Send**, then type the path of a file or folder, or drag it into the terminal.
2. Parcel reads it and shows a 64-character code. Press `c` to copy it.
3. Send the code to the other person, and keep Parcel open while they download.

### Receive

1. Choose **Receive** and paste the code.
2. Parcel shows the speed, the time left, and whether the transfer is direct or relayed. Press `esc` to pause. Paste the code again later, or resume it from **Seeds**, and it carries on where it stopped.
3. The file is saved in `~/Downloads`. If a file with that name is already there, Parcel picks a new name instead of overwriting it.

### Seeds

Lists the files you share and the downloads you haven't finished. `c` copies a file's code, `r` resumes a download, and `x` stops sharing a file.

Files you send or receive stay shared whenever Parcel is open, until you remove them here. Parcel keeps its own copy of each one in `~/.parcel`, so you can move or delete the original. Removing a file frees that space. If someone is downloading from you when you quit, Parcel asks first.

---

## How it works

```text
You share a file      → Parcel splits it into chunks and tells the Parcel server
                        that you have it
Someone pastes the code → the server tells their Parcel who has the file
Their Parcel connects to you directly, or through the server's relay
Chunks arrive from up to 8 people at once, each checked as it arrives
The whole file is checked against the code, saved, and shared in turn
```

- **The code is the file's SHA-256 hash.** Anyone with the code can download the file, so share the code as carefully as you would the file.
- **The server never sees the code.** It only sees a lookup ID made from the code, which can't be turned back into it.
- **Connections are encrypted** with Noise (`Noise_XXpsk0_25519_ChaChaPoly_SHA256`). The code is part of the key, so only someone who has it can connect to you, and the relay passes on bytes it can't read.
- **A wrong file is never saved.** Each chunk is checked against its hash, and the finished file against the code. Parts from a peer that sends bad data are thrown away and fetched from someone else.
- **Downloads resume.** Finished chunks are kept when you pause, quit or lose your connection.

The server can still see IP addresses, the size of relayed transfers, and whether someone shares a file whose code it already knows.

### Direct or relayed

Parcel connects straight to the person sharing the file when it can: on the same network, or when their computer accepts incoming connections on port 9000. Otherwise the transfer goes through the relay, which is slower. Parcel doesn't do hole punching yet, so transfers between two home networks usually go through the relay.

### The Windows firewall prompt

The first time you run Parcel, Windows asks whether to allow it on your networks. Allow private networks, so people on the same network can download from you directly. If you don't, Parcel still works, but their downloads go through the relay.

### Two copies on one computer

Parcel runs once per home folder. To run a second copy, for example to try a transfer on one computer, give it its own folder:

```bash
PARCEL_HOME=~/.parcel-2 parcel
```

In PowerShell: `$env:PARCEL_HOME="$HOME\.parcel-2"; parcel`. The second copy uses another port, since the first has port 9000.

### Older versions

v2.1 can't exchange files with v1.0 or v2.0, so both people need v2.1. The server still runs transfers between older clients.

---

## Configuration

| Variable | Default | Purpose |
| :------- | :------ | :------ |
| `PARCEL_RELAY` | `139.59.60.82:8080` | The Parcel server's relay |
| `PARCEL_TRACKER` | relay host, port `9090` | The Parcel server's tracker |
| `PARCEL_P2P_PORT` | `9000` | Port for incoming connections. Another free port is used if it's taken. |
| `PARCEL_HOME` | `~/.parcel` | Keys, shared files and logs |
| `PARCEL_DOWNLOADS` | `~/Downloads` | Where received files are saved |
| `PARCEL_FORCE_RELAY` | `0` | `1` sends every transfer through the relay, for testing |

Logs are written to `logs/parcel.log` inside `PARCEL_HOME`.

---

## Self-host the server

One binary runs the tracker (port 9090), the relay (port 8080) and a STUN server (port 3478). To put it on an Ubuntu server:

```bash
VPS_IP=your.server.ip ./scripts/deploy.sh
export PARCEL_RELAY=your.server.ip:8080
```

See [docs/deployment.md](docs/deployment.md) for what the script does and how to go back to the previous version.

---

## Build from source

Requires **Go 1.26.3** or later.

```bash
git clone https://github.com/zenmakek/parcel.git
cd parcel
go run ./client
```

`make build` and `make build-server` put binaries in `bin/`, and `make test` runs the checks.

To try Parcel without the public server, run your own and point two copies at it:

```bash
go run ./server
PARCEL_RELAY=localhost:8080 go run ./client
PARCEL_RELAY=localhost:8080 PARCEL_HOME=/tmp/parcel-2 go run ./client
```

---

## Roadmap

- [x] OTP-based relay transfer (v1.0)
- [x] Content addressing and resumable, chunked downloads
- [x] Peer identity (Ed25519)
- [x] Tracker and relay
- [x] Encrypted peer connections (Noise)
- [x] Downloading from several people at once
- [ ] Hole punching, so more transfers are direct
- [ ] A DHT, so peers can find each other without the server
- [ ] Sharing a file before it has finished downloading
- [ ] A command-line mode for scripts and servers
- [ ] LAN discovery
- [ ] Mobile clients
