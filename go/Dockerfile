# syntax=docker/dockerfile:1
#
# One module, several targets:
#   server, dronesim   runtime images used by docker-compose.yml
#   test               `make test-go`: go vet and go test -race, run by scripts/test-go.sh against
#                      a throwaway PostgreSQL (`docker build` can't reach one, so this stage is an
#                      image whose default command runs the suite)
#   lint               `make lint`: golangci-lint

FROM golang:1.27.5-trixie AS base
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .

FROM base AS build
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server && \
    CGO_ENABLED=0 go build -trimpath -o /out/dronesim ./cmd/dronesim

# The race detector needs cgo; the golang image ships gcc.
FROM base AS test
ENV CGO_ENABLED=1
CMD ["sh", "-c", "go vet ./... && go test -race -count=1 ./..."]

FROM base AS lint
COPY --from=golangci/golangci-lint:v2.16.0 /usr/bin/golangci-lint /usr/local/bin/golangci-lint
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/root/.cache/golangci-lint \
    golangci-lint run ./...

# Runtime base: curl for the Compose health check, and an unprivileged user. /run/kmod is where
# dronesim mounts kmod's socket volume; it belongs to the same uid as in kmod's image, whichever
# container mounts the volume first.
FROM debian:trixie-20261123-slim AS runtime
RUN apt-get update && \
    apt-get install -y --no-install-recommends curl && \
    rm -rf /var/lib/apt/lists/* && \
    useradd --system --uid 10001 --no-create-home app && \
    install -d -o app -g app /run/kmod
USER app

FROM runtime AS dronesim
COPY --from=build /out/dronesim /usr/local/bin/dronesim
ENTRYPOINT ["dronesim"]

# Last, so a plain `docker build go/` produces the server.
FROM runtime AS server
COPY --from=build /out/server /usr/local/bin/server
EXPOSE 8080
ENTRYPOINT ["server"]
CMD ["serve"]
