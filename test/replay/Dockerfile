FROM golang:1.27.5 AS build
WORKDIR /project
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
  CGO_ENABLED=0 go build -trimpath -o /flight-recorder ./cmd/flight-recorder \
  && go run ./test/replay /replay

FROM debian:13 AS logs
RUN apt-get update && apt-get install -y --no-install-recommends systemd-journal-remote
COPY --from=build /replay/logs.export /logs.export
RUN /usr/lib/systemd/systemd-journal-remote --output=/logs.journal /logs.export

FROM debian:13
RUN apt-get update && apt-get install -y --no-install-recommends systemd tzdata && rm -rf /var/lib/apt/lists/*
ENV TZ=Europe/Berlin
COPY --from=build /flight-recorder /usr/bin/flight-recorder
COPY --from=build /replay /replay
COPY --from=logs --chmod=0644 /logs.journal /replay/logs.journal
USER nobody
ENTRYPOINT ["/usr/bin/flight-recorder", "mcp", "--replay", "/replay"]
