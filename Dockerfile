FROM golang:1.27.5-trixie@sha256:523e75d7317f946a01ec5c2be132f9b54a7440a23c82cc1c05410652921e8001 AS go-tools

FROM go-tools AS runtime-snapshot
ARG TARGETARCH
WORKDIR /runtime-lock
COPY packaging/runtime/prepare.go packaging/runtime/lock.json ./
RUN --mount=type=bind,source=packaging/runtime,target=/cache \
    go run prepare.go -arch "$TARGETARCH" -cache /cache -out /wolfi-runtime.tar.gz
RUN --mount=type=bind,source=packaging/runtime,target=/cache \
    sh /cache/fetch-updates.sh "$TARGETARCH" /packages

# The saved layer restores its APK database. Pin changed base packages in
# updates.lock so installed files and the scanner's package inventory agree.
FROM cgr.dev/chainguard/wolfi-base@sha256:cc7d4006ee760d035bbfb8475cabbed324d2ee400bfce8972742a318608d31fd AS runtime-base
ARG VERSION=v1.3.0-beta.2
ARG REVISION=unknown
LABEL org.opencontainers.image.title="Antennarr" org.opencontainers.image.version="${VERSION}" org.opencontainers.image.licenses="GPL-3.0-or-later" org.opencontainers.image.source="https://github.com/fxPPC/Antennarr" org.opencontainers.image.revision="${REVISION}"
RUN --network=none --mount=type=bind,from=runtime-snapshot,source=/wolfi-runtime.tar.gz,target=/tmp/wolfi-runtime.tar.gz \
    --mount=type=bind,from=runtime-snapshot,source=/packages,target=/packages \
    tar -xzpf /tmp/wolfi-runtime.tar.gz -C / && \
    xargs apk --no-network --no-cache --repositories-file /dev/null -X /packages add < /packages/world && \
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
