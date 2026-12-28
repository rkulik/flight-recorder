GOLANGCI_LINT_VERSION := v2.16.0

.PHONY: build lint test test-container replay

build:
	CGO_ENABLED=0 go build -trimpath -o dist/flight-recorder ./cmd/flight-recorder

# Docker would create missing folders as root, and the linter could not write to them.
lint:
	mkdir -p "$$(go env GOMODCACHE)" "$$(go env GOCACHE)"
	docker run --rm --user "$$(id -u):$$(id -g)" --env HOME=/tmp --env GOFLAGS=-buildvcs=false --env GOCACHE=/go/build \
		--volume "$(CURDIR):/project" --volume "$$(go env GOMODCACHE):/go/pkg/mod" --volume "$$(go env GOCACHE):/go/build" --workdir /project \
		golangci/golangci-lint:$(GOLANGCI_LINT_VERSION) golangci-lint run

test:
	go test ./...

test-container:
	go test -count=1 -tags container ./test/container ./test/replay

# Builds an image that answers like a server on the evening of the outage.
replay:
	docker build --quiet --file test/replay/Dockerfile --tag flight-recorder-replay .
