FROM debian:13 AS logs
RUN apt-get update && apt-get install -y --no-install-recommends systemd-journal-remote
COPY replay/logs.export /logs.export
RUN /usr/lib/systemd/systemd-journal-remote --output=/logs.journal /logs.export

FROM debian:13
RUN apt-get update && apt-get install -y --no-install-recommends systemd tzdata && rm -rf /var/lib/apt/lists/*
ENV TZ=Europe/Berlin
COPY flight-recorder /usr/bin/flight-recorder
COPY replay /replay
COPY --from=logs --chmod=0644 /logs.journal /replay/logs.journal
USER nobody
ENTRYPOINT ["/usr/bin/flight-recorder", "mcp", "--replay", "/replay"]
