#!/bin/sh
set -e

if ! getent passwd flight-recorder > /dev/null; then
  useradd --system --user-group --no-create-home --home-dir /var/lib/flight-recorder \
    --shell /usr/sbin/nologin flight-recorder
fi

if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
  systemctl enable flight-recorder.service
  systemctl restart flight-recorder.service
fi
