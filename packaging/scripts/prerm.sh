#!/bin/sh
set -e
# Only stopped, not disabled: a reinstall then starts it again (see postinst).
if [ "$1" = remove ] && [ -d /run/systemd/system ]; then
	systemctl stop ambe-server.service || true
fi
