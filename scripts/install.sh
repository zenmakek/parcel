#!/bin/bash
# Installs Parcel on Linux or macOS from a GitHub release, after checking the
# download against the release's checksums.txt.
#
#   curl -fsSL https://raw.githubusercontent.com/zenmakek/parcel/main/scripts/install.sh | bash
#   curl -fsSL .../install.sh | bash -s -- v2.1.0     # a chosen version
#
# PARCEL_INSTALL_DIR picks the folder, /usr/local/bin by default.
# PARCEL_API_URL and PARCEL_DOWNLOAD_URL point at another copy of the
# releases, for tests and mirrors.
set -euo pipefail

REPO="zenmakek/parcel"
API_URL="${PARCEL_API_URL:-https://api.github.com/repos/$REPO}"
DOWNLOAD_URL="${PARCEL_DOWNLOAD_URL:-https://github.com/$REPO/releases/download}"
INSTALL_DIR="${PARCEL_INSTALL_DIR:-/usr/local/bin}"

RED='\033[0;31m'
GREEN='\033[0;32m'
CYAN='\033[0;36m'
MUTED='\033[0;37m'
BOLD='\033[1m'
RESET='\033[0m'

info()    { echo -e "  ${CYAN}→${RESET} $1"; }
success() { echo -e "  ${GREEN}✓${RESET} $1"; }
warn()    { echo -e "  ${MUTED}!${RESET} $1"; }
fail()    { echo -e "  ${RED}✗ Error:${RESET} $1" >&2; exit 1; }

print_banner() {
    echo ""
    echo -e "${CYAN}${BOLD}"
    echo "  ██████╗  █████╗ ██████╗  ██████╗███████╗██╗     "
    echo "  ██╔══██╗██╔══██╗██╔══██╗██╔════╝██╔════╝██║     "
    echo "  ██████╔╝███████║██████╔╝██║     █████╗  ██║     "
    echo "  ██╔═══╝ ██╔══██║██╔══██╗██║     ██╔══╝  ██║     "
    echo "  ██║     ██║  ██║██║  ██║╚██████╗███████╗███████╗"
    echo "  ╚═╝     ╚═╝  ╚═╝╚═╝  ╚═╝ ╚═════╝╚══════╝╚══════╝"
    echo -e "${RESET}"
    echo -e "${MUTED}  No accounts. No links. Just a code.${RESET}"
    echo ""
}

check_dependencies() {
    for cmd in curl uname mktemp install; do
        command -v "$cmd" >/dev/null 2>&1 || fail "$cmd is required but not installed."
    done
    if command -v sha256sum >/dev/null 2>&1; then
        SHA256="sha256sum"
    elif command -v shasum >/dev/null 2>&1; then
        SHA256="shasum -a 256"
    else
        fail "sha256sum or shasum is needed to check the download."
    fi
}

detect_platform() {
    case "$(uname -s)" in
        Linux)  OS="linux" ;;
        Darwin) OS="darwin" ;;
        *)      fail "This installer is for Linux and macOS. On Windows, download parcel-windows-amd64.exe from https://github.com/$REPO/releases" ;;
    esac
    case "$(uname -m)" in
        x86_64|amd64)  ARCH="amd64" ;;
        aarch64|arm64) ARCH="arm64" ;;
        *)             fail "Unsupported processor: $(uname -m)" ;;
    esac
    BINARY="parcel-$OS-$ARCH"
    info "Platform: $OS-$ARCH"
}

# choose_version sets VERSION to the one asked for, or the latest release.
choose_version() {
    VERSION="${1:-}"
    if [ -z "$VERSION" ]; then
        info "Finding the latest release..."
        VERSION="$(curl -fsSL "$API_URL/releases/latest" 2>/dev/null |
            sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)" || true
        [ -n "$VERSION" ] || fail "Couldn't find the latest release. Check your connection, or see https://github.com/$REPO/releases"
    fi
    case "$VERSION" in
        [0-9]*) VERSION="v$VERSION" ;;
    esac
    case "$VERSION" in
        v[0-9]*) ;;
        *) fail "\"$VERSION\" isn't a version. Versions look like v2.1.0." ;;
    esac
    info "Version: $VERSION"
}

download() {
    TMP="$(mktemp -d "${TMPDIR:-/tmp}/parcel-install.XXXXXX")"
    trap 'rm -rf "$TMP"' EXIT

    info "Downloading $BINARY..."
    curl -fsSL "$DOWNLOAD_URL/$VERSION/$BINARY" -o "$TMP/parcel" ||
        fail "Couldn't download $BINARY for $VERSION. See https://github.com/$REPO/releases for the versions and platforms there are."
}

verify() {
    # releases before v2.1.0 were published without checksums
    case "$VERSION" in
        v1.*|v2.0.*)
            warn "$VERSION has no checksums file, so the download can't be checked."
            return
            ;;
    esac

    curl -fsSL "$DOWNLOAD_URL/$VERSION/checksums.txt" -o "$TMP/checksums.txt" ||
        fail "Couldn't download checksums.txt for $VERSION."
    expected="$(awk -v f="$BINARY" '$2 == f || $2 == "*" f { print $1 }' "$TMP/checksums.txt")"
    [ -n "$expected" ] || fail "checksums.txt has no entry for $BINARY."
    actual="$($SHA256 "$TMP/parcel" | awk '{ print $1 }')"
    [ "$actual" = "$expected" ] || fail "The download doesn't match its checksum, so it wasn't installed. Please try again."
    success "Checksum matches"
}

install_binary() {
    SUDO=""
    if ! mkdir -p "$INSTALL_DIR" 2>/dev/null || [ ! -w "$INSTALL_DIR" ]; then
        command -v sudo >/dev/null 2>&1 ||
            fail "Can't write to $INSTALL_DIR. Set PARCEL_INSTALL_DIR to a folder you own."
        info "Asking for your password to install into $INSTALL_DIR..."
        SUDO="sudo"
        $SUDO mkdir -p "$INSTALL_DIR"
    fi
    $SUDO install -m 755 "$TMP/parcel" "$INSTALL_DIR/parcel"
    success "Installed Parcel $VERSION to $INSTALL_DIR/parcel"
}

check_path() {
    case ":$PATH:" in
        *":$INSTALL_DIR:"*) ;;
        *)
            echo ""
            warn "$INSTALL_DIR is not in your PATH. Add this line to ~/.bashrc or ~/.zshrc:"
            echo ""
            echo "    export PATH=\"\$PATH:$INSTALL_DIR\""
            return
            ;;
    esac
    found="$(command -v parcel 2>/dev/null || true)"
    if [ -n "$found" ] && [ "$found" != "$INSTALL_DIR/parcel" ]; then
        warn "Another parcel at $found comes first in your PATH."
    fi
}

print_next_steps() {
    echo ""
    echo -e "  ${BOLD}Get started:${RESET}"
    echo ""
    echo -e "  ${CYAN}parcel${RESET}    open Parcel, then choose Send or Receive"
    echo ""
    echo -e "  ${MUTED}Received files are saved to ~/Downloads.${RESET}"
    echo -e "  ${MUTED}Docs: https://github.com/$REPO${RESET}"
    echo ""
}

main() {
    print_banner
    check_dependencies
    detect_platform
    choose_version "$@"
    download
    verify
    install_binary
    check_path
    print_next_steps
}

main "$@"
