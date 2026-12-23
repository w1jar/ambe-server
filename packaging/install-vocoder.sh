#!/bin/sh
# Installs md380-emu, the software vocoder, from DVSwitch's apt repository.
# ambe-server-install.service runs it as root when the control panel asks for
# it. It takes no input. How it goes is in $DIR, for the panel.
#
# The key and the source are where nodespot puts them, so that both programs
# on one computer agree.
set -eu
umask 022

DIR=/run/ambe-server-install
REQUEST=/run/ambe-server/install-vocoder
OUR_KEY=/usr/share/ambe-server/dvswitch-keyring.gpg
KEYRING=/usr/share/keyrings/dvswitch-keyring.gpg
LIST=/etc/apt/sources.list.d/dvswitch.list
REPO=http://dvswitch.org/DVSwitch_Repository

state() {
	printf '%s\n' "$1" >"$DIR/state.new"
	mv "$DIR/state.new" "$DIR/state"
}
die() {
	echo "$*"
	exit 1
}
installed() { [ "$(dpkg-query -W -f '${db:Status-Status}' md380-emu 2>/dev/null)" = installed ]; }

mkdir -p "$DIR"
: >"$DIR/log"
state running
rm -f "$REQUEST"
finish() {
	if [ "$1" -eq 0 ]; then state "done"; else state failed; fi
	cat "$DIR/log" >&3
}
trap 'finish $?' EXIT
exec 3>&1 >>"$DIR/log" 2>&1

if installed && [ -x /opt/md380-emu/md380-emu ]; then
	echo "md380-emu is already installed."
	exit 0
fi
case "$(dpkg --print-architecture)" in
amd64 | arm64) ;;
*) die "md380-emu needs a 64-bit system (amd64 or arm64)." ;;
esac
# apt takes no repository that is signed in the future.
[ "$(date +%Y)" -ge 2026 ] || die "The date of this computer is wrong: $(date). Set it, then try again."

if grep -rqs '^[^#]*dvswitch\.org' /etc/apt/sources.list /etc/apt/sources.list.d; then
	echo "The DVSwitch repository is set up already."
else
	echo "Setting up the DVSwitch repository."
	install -m 0644 "$OUR_KEY" "$KEYRING"
	# Its bookworm packages are for later systems too: the programs in them
	# need no libraries.
	echo "deb [signed-by=$KEYRING] $REPO bookworm hamradio" >"$LIST"
fi

export DEBIAN_FRONTEND=noninteractive
apt-get update -o DPkg::Lock::Timeout=600 || echo "Not all package lists could be read. Going on."
apt-get install -y --no-install-recommends -o Dpkg::Use-Pty=0 -o DPkg::Lock::Timeout=600 \
	-o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold md380-emu </dev/null

# The package has a service of its own, open to the whole network. ambe-server
# starts the program itself.
systemctl disable --now md380-emu.service
echo "Done."
