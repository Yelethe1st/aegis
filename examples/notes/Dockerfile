# Cross-compiles for the target platform, as in the repository Dockerfile.
# The sample service for databases (ADR 0021): notes migrate, then notes.
FROM --platform=$BUILDPLATFORM golang:1.27.3@sha256:e519d3b0a5b285e5aa53ab9eef02bc6bbb9cb04608389b743a136a9ce75f0d1e AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
COPY examples/notes/main.go examples/notes/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -o /notes ./examples/notes
FROM scratch
LABEL org.opencontainers.image.source="https://github.com/Yelethe1st/aegis" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /notes /notes
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/notes"]
