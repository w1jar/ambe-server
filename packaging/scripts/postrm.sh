#!/bin/sh
set -e
if [ "$1" = purge ]; then
	rm -f /etc/systemd/system/multi-user.target.wants/ambe-server.service
	rm -rf /var/lib/ambe-server /var/lib/private/ambe-server
fi
if [ -d /run/systemd/system ]; then
	systemctl daemon-reload || true
fi
