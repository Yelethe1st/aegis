# The build stage runs on the build host's platform and cross-compiles for the
# target, so a multi-platform release needs no emulation (scripts/release).
FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY api api
COPY internal internal
COPY cmd/controller cmd/controller
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /controller ./cmd/controller
FROM scratch
# The source label links the GHCR package to the repository.
LABEL org.opencontainers.image.source="https://github.com/Yelethe1st/aegis" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.title="aegis-controller"
COPY --from=build /controller /controller
USER 65532:65532
ENTRYPOINT ["/controller"]
