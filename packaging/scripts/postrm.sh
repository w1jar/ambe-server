#!/bin/sh
set -e
if [ "$1" = purge ]; then
	rm -f /etc/systemd/system/multi-user.target.wants/ambe-server.service
fi
if [ -d /run/systemd/system ]; then
	systemctl daemon-reload || true
fi
