#!/usr/bin/env bash
# Runs the Go suite (`make test-go`): go vet and go test -race, against a throwaway PostgreSQL.
#
# The integration tests need a real database, and `docker build` has neither a network to a
# database nor the Docker socket, so the `test` stage is built as an image and run here. The
# script starts PostgreSQL in a container on a private network, runs the tests on that network
# with TEST_DATABASE_URL pointing at it (each test creates and drops its own database), and
# removes both afterwards, pass or fail.
set -euo pipefail
cd "$(dirname "$0")/.."

PG_IMAGE=postgres:18.7-alpine3.25 # keep in step with docker-compose.yml
name="dronewatch-gotest-$$"

cleanup() {
  docker rm -f "$name-pg" >/dev/null 2>&1 || true
  docker network rm "$name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker network create "$name" >/dev/null
# fsync off and a RAM disk: the data is thrown away, so durability only costs time.
docker run -d --name "$name-pg" --network "$name" --tmpfs /var/lib/postgresql \
  -e POSTGRES_PASSWORD=test "$PG_IMAGE" -c fsync=off -c max_connections=200 >/dev/null

# Over TCP, like the Compose health check: during first-run init the entrypoint's temporary
# server listens only on the Unix socket.
for _ in $(seq 60); do
  if docker exec "$name-pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; then break; fi
  sleep 1
done
docker exec "$name-pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null

docker build --progress=plain --target test -t dronewatch/go-test:dev go
# Named volumes keep the module and build caches between runs (a docker build cache mount is
# not available to docker run). -count=1 in the image's command means tests always re-run.
docker run --rm --network "$name" \
  -e TEST_DATABASE_URL="postgres://postgres:test@$name-pg:5432/postgres" \
  -v dronewatch-go-mod:/go/pkg/mod -v dronewatch-go-build:/root/.cache/go-build \
  dronewatch/go-test:dev
