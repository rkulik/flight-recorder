#!/bin/sh
set -e

if ! getent passwd flight-recorder > /dev/null; then
  useradd --system --user-group --no-create-home --home-dir /var/lib/flight-recorder \
    --shell /usr/sbin/nologin flight-recorder
fi

if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
  # The second argument is the version installed before. An update respects that the owner has switched the service off.
  if [ -z "$2" ]; then
    systemctl enable flight-recorder.service
  fi
  if systemctl is-enabled --quiet flight-recorder.service; then
    systemctl restart flight-recorder.service
  fi
fi
