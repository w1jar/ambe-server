#!/bin/sh
# ambe-server installer: adds the signed apt repository and installs the package.
#   curl -fsSL https://w1jar.github.io/ambe-server/install.sh | sudo sh
# Run as root. Safe to run again (it also acts as an upgrade).
# Update channel: stable (default). AMBE_SERVER_CHANNEL=beta selects the beta
# suite; without it, the channel of an existing install is kept.
# While there is no release yet, a new install takes the beta suite and says so.
set -eu

# Base URL of the apt repository (GitHub Pages of the public repo).
APT_URL="${AMBE_SERVER_APT_URL:-https://w1jar.github.io/ambe-server}"
KEYRING=/usr/share/keyrings/ambe-server-archive-keyring.gpg
LIST=/etc/apt/sources.list.d/ambe-server.list
CONF=/etc/default/ambe-server

say() { printf '%s\n' "ambe-server-install: $*"; }
die() { printf '%s\n' "ambe-server-install: error: $*" >&2; exit 1; }

[ "$(id -u)" -eq 0 ] || die "run as root (for example: curl -fsSL $APT_URL/install.sh | sudo sh)"

SUITE=${AMBE_SERVER_CHANNEL:-}
case "$SUITE" in
"" | stable | beta) ;;
*) die "AMBE_SERVER_CHANNEL must be 'stable' or 'beta'" ;;
esac

command -v apt-get >/dev/null 2>&1 || die "apt-get not found: the packages are for Debian and Raspberry Pi OS"
ARCH=$(dpkg --print-architecture)
case "$ARCH" in
arm64 | amd64 | armhf) ;;
*) die "unsupported architecture '$ARCH' (supported: arm64, amd64, armhf)" ;;
esac

fetch() { # fetch URL DEST
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --retry 3 -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1"
	else
		die "need curl or wget (apt-get install curl)"
	fi
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

say "downloading the repository key"
fetch "$APT_URL/ambe-server-archive-keyring.gpg" "$tmp/keyring.gpg" || die "could not download $APT_URL/ambe-server-archive-keyring.gpg"
[ -s "$tmp/keyring.gpg" ] || die "downloaded key is empty"

if [ -z "$SUITE" ] && [ -r "$LIST" ]; then
	# keep the channel chosen earlier
	SUITE=$(awk '$1 == "deb" && ($(NF-1) == "stable" || $(NF-1) == "beta") { print $(NF-1); exit }' "$LIST")
fi
if [ -z "$SUITE" ]; then
	SUITE=stable
	# latest.json appears with the first release
	if ! fetch "$APT_URL/latest.json" "$tmp/latest.json" 2>/dev/null &&
		fetch "$APT_URL/latest-beta.json" "$tmp/latest.json" 2>/dev/null; then
		SUITE=beta
		say "there is no stable release yet: using the beta channel"
	fi
fi

install -d -m 0755 /usr/share/keyrings
install -m 0644 "$tmp/keyring.gpg" "$KEYRING"
printf '%s\n' "deb [signed-by=$KEYRING] $APT_URL $SUITE main" >"$tmp/list"
if ! cmp -s "$tmp/list" "$LIST" 2>/dev/null; then
	install -m 0644 "$tmp/list" "$LIST"
	say "wrote $LIST ($SUITE)"
fi

say "updating the package list (ambe-server source only)"
apt-get update -o DPkg::Lock::Timeout=600 \
	-o Dir::Etc::sourcelist=sources.list.d/ambe-server.list \
	-o Dir::Etc::sourceparts=- \
	-o APT::Get::List-Cleanup=0
say "installing ambe-server"
# --force-confold: keep edited settings instead of asking.
DEBIAN_FRONTEND=noninteractive apt-get install -y -o DPkg::Lock::Timeout=600 -o Dpkg::Options::=--force-confold ambe-server

say "installed $(ambe-server -version)"
DEVICE=$(sed -n 's/^DEVICE=//p' "$CONF" 2>/dev/null | tail -n 1 | tr -d "\"'")
if [ -n "$DEVICE" ] && [ ! -e "$DEVICE" ]; then
	say "there is no $DEVICE yet. Plug the stick in, or set DEVICE in $CONF"
	say "and run: sudo systemctl restart ambe-server"
	for f in /dev/serial/by-id/*; do
		[ -e "$f" ] && say "  found here: $f"
	done
fi
say "log: journalctl -u ambe-server"
