# syntax=docker/dockerfile:1
#
# Targets:
#   build     compiles kmod_sim and kevent_dump (`make kmod-golden` runs kevent_dump from here)
#   test      `make test-c`: the C tests under ASan and UBSan (never cached by the Makefile)
#   lint      `make lint`: GCC's static analyzer
#   runtime   the image docker-compose.yml runs

FROM debian:trixie-20261123-slim AS base
RUN apt-get update && \
    apt-get install -y --no-install-recommends gcc libc6-dev make && \
    rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY . .

FROM base AS build
RUN make

FROM base AS test
RUN make test

FROM base AS lint
RUN make lint

# The socket directory belongs to the unprivileged user (uid 10001, as in the Go images), so the
# shared volume mounted there starts out writable for kmod and reachable for dronesim.
FROM debian:trixie-20261123-slim AS runtime
RUN useradd --system --uid 10001 --no-create-home app && \
    install -d -o app -g app /run/kmod
COPY --from=build /src/build/kmod_sim /src/build/kevent_dump /usr/local/bin/
USER app
ENTRYPOINT ["kmod_sim"]
