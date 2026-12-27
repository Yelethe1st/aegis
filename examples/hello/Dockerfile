# Cross-compiles for the target platform, as in the repository Dockerfile.
FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
ARG TARGETOS TARGETARCH
# Lab only: a nonempty FAULT builds a release whose greetings all fail with
# 500, for the canary-abort exercise (test/e2e/delivery_test.go).
ARG FAULT=""
# Optional: a version the greeting reports in its Aegis-Sample-Version
# header, so the request-weighted canary exercise can tell releases apart.
ARG VERSION=""
WORKDIR /src
COPY examples/hello/main.go .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-X main.fault=${FAULT} -X main.version=${VERSION}" -o /hello main.go
FROM scratch
LABEL org.opencontainers.image.source="https://github.com/Yelethe1st/aegis" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /hello /hello
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/hello"]
