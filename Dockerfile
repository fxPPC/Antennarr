FROM golang:1.27.5-trixie@sha256:523e75d7317f946a01ec5c2be132f9b54a7440a23c82cc1c05410652921e8001 AS go-tools

FROM go-tools AS runtime-packages
ARG TARGETARCH
RUN --mount=type=bind,source=packaging/runtime,target=/cache \
    sh /cache/fetch-updates.sh "$TARGETARCH" /packages

FROM cgr.dev/chainguard/wolfi-base@sha256:b703df354bf5476e0acc2480d13de2fd91515d2fb817820ccadc7bc5585917d0 AS runtime-base
ARG VERSION=v1.3.0-beta.3
ARG REVISION=unknown
LABEL org.opencontainers.image.title="Antennarr" org.opencontainers.image.version="${VERSION}" org.opencontainers.image.licenses="GPL-3.0-or-later" org.opencontainers.image.source="https://github.com/fxPPC/Antennarr" org.opencontainers.image.revision="${REVISION}"
RUN --network=none --mount=type=bind,from=runtime-packages,source=/packages,target=/packages \
    xargs apk --no-network --no-cache --repositories-file /dev/null -X /packages add < /packages/world && \
    apk info -v | LC_ALL=C sort > /tmp/installed && \
    tr '=' '-' < /packages/world | LC_ALL=C sort > /tmp/expected && \
    diff -u /tmp/expected /tmp/installed && rm /tmp/expected /tmp/installed && \
    ffmpeg -version && ffprobe -version && setpriv --version
WORKDIR /opt/antennarr
COPY docs/licenses /usr/share/doc/antennarr/licenses
COPY LICENSE /usr/share/doc/antennarr/LICENSE
COPY packaging/entrypoint.sh /usr/local/bin/antennarr-entrypoint
RUN chmod 755 /usr/local/bin/antennarr-entrypoint
USER 0:0
EXPOSE 39192-39198
HEALTHCHECK --interval=30s --timeout=3s --start-period=30s CMD ["/usr/local/bin/antennarr", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/antennarr-entrypoint"]

FROM go-tools AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CI tests this source revision on both architectures before release builds.
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /antennarr ./cmd/antennarr && sh packaging/source-bundle.sh /antennarr-source.tar.gz

FROM runtime-base AS runtime
COPY --from=build /antennarr /usr/local/bin/antennarr
COPY --from=build /antennarr-source.tar.gz /usr/share/doc/antennarr/source.tar.gz
