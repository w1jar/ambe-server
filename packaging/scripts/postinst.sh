#!/bin/sh
set -e
[ "$1" = configure ] || exit 0
[ -d /run/systemd/system ] || exit 0
systemctl daemon-reload
if [ -z "${2:-}" ]; then
	systemctl enable ambe-server.service || true
fi
# After an upgrade, or a reinstall that kept the settings, a service that was
# turned off stays off.
if systemctl is-enabled --quiet ambe-server.service; then
	systemctl restart ambe-server.service || true
fi
