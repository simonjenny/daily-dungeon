# syntax=docker/dockerfile:1
# Mehrstufiger Build: statische Binary (kein CGO, SQLite via modernc) in ein
# distroless-static-Image ohne Shell, ohne Paketmanager, ohne libc.
ARG GO_VERSION=1.27

# Läuft immer auf der Build-Plattform und kreuzkompiliert: arm64 ohne QEMU-Emulation (Minuten schneller).
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOFLAGS=-trimpath go build -ldflags="-s -w" -o /out/server ./cmd/server \
 && mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot
# Datenverzeichnis gehört dem unprivilegierten Benutzer (UID 65532);
# ein Named Volume übernimmt diese Rechte beim ersten Start.
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build /out/server /server
USER 65532:65532
ENV DUNGEON_ADDR=:2222 \
    DUNGEON_HOST_KEY=/data/host_ed25519 \
    DUNGEON_DB=/data/dungeon.db
EXPOSE 2222
VOLUME /data
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD ["/server", "--healthcheck"]
ENTRYPOINT ["/server"]
