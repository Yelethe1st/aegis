FROM golang:1.27.3@sha256:e519d3b0a5b285e5aa53ab9eef02bc6bbb9cb04608389b743a136a9ce75f0d1e AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY api api
COPY internal internal
COPY cmd/controller cmd/controller
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /controller ./cmd/controller
FROM scratch
# The source label links the GHCR package to the repository.
LABEL org.opencontainers.image.source="https://github.com/Yelethe1st/aegis" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.title="aegis-controller"
COPY --from=build /controller /controller
USER 65532:65532
ENTRYPOINT ["/controller"]
