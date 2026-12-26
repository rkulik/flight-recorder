#!/bin/sh
set -e

if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
fi

if [ "$1" = purge ]; then
  rm -f /etc/systemd/system/multi-user.target.wants/flight-recorder.service
  rm -rf /var/lib/flight-recorder
  if getent passwd flight-recorder > /dev/null; then
    userdel flight-recorder
  fi
fi
