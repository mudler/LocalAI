# The localai/relay image: a gated LocalAI relay and nothing else.
#
# Build from the repository root:
#   docker build -f relay/Dockerfile -t localai/relay .
#
# The image holds one static binary (cmd/localai-relay), which has the flags of
# `local-ai p2p relay`. It has no shell, no certificates and no package
# manager. It runs as a user without privileges and keeps its key and its
# allowlist in /data.

# The build stage runs on the platform of the builder and cross compiles, so a
# multi-arch build needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
# Whole source trees, not a list of packages: a list breaks the build each time
# the relay gets a new import. Only what the relay imports is compiled.
COPY cmd ./cmd
COPY core ./core
COPY internal ./internal
COPY pkg ./pkg
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w" -o /out/localai-relay ./cmd/localai-relay
# The data folder must exist and belong to the runtime user, because a
# scratch image has no tools to create it.
RUN mkdir -p /out/data && chown 10001:10001 /out/data && chmod 0700 /out/data

FROM scratch
COPY --from=build /out/localai-relay /localai-relay
COPY --from=build --chown=10001:10001 /out/data /data
USER 10001:10001
ENV LOCALAI_RELAY_DATA=/data
VOLUME /data
EXPOSE 4001/tcp 4001/udp
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/localai-relay", "--healthcheck"]
ENTRYPOINT ["/localai-relay"]
