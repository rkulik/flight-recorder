ARG DEBIAN=13
FROM debian:${DEBIAN} AS base
RUN apt-get update \
  && apt-get install -y --no-install-recommends dbus iproute2 systemd systemd-sysv \
  && rm -rf /var/lib/apt/lists/* \
  && systemctl mask getty.target console-getty.service systemd-logind.service \
  && useradd --create-home --groups systemd-journal agent \
  && useradd --create-home stranger
STOPSIGNAL SIGRTMIN+3
CMD ["/bin/sh", "-c", "mount -o remount,rw /sys/fs/cgroup && exec /sbin/init"]

FROM base
RUN useradd --system --no-create-home --shell /usr/sbin/nologin flight-recorder
COPY flight-recorder /usr/bin/flight-recorder
COPY flight-recorder.service /usr/lib/systemd/system/flight-recorder.service
RUN systemctl enable flight-recorder.service
