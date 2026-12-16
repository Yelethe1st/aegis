# Negative control for exposed-secret scanning (ADR 0019): the hello example
# with a fake RSA private key at /etc/aegis/deploy-key.pem. The key is not
# real and opens nothing; its body is the constant in
# test/e2e/scanning_test.go, which checks that Trivy Operator reports the
# file but never the value. The PEM header is assembled at build time, so
# this repository's own secret scan does not match the Dockerfile.
# Published by .github/workflows/secret-fixture.yaml, by hand.
FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY examples/hello/main.go .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -o /hello main.go
RUN printf -- '-----BEGIN %s-----\n%s\n-----END %s-----\n' 'RSA PRIVATE KEY' \
      'MIIEowIBAAKCAQEAaegisFixtureNotARealKeyForTrivyOperatorEndToEndTests0123456789' \
      'RSA PRIVATE KEY' > /deploy-key.pem
FROM scratch
LABEL org.opencontainers.image.source="https://github.com/Yelethe1st/aegis" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /hello /hello
COPY --from=build /deploy-key.pem /etc/aegis/deploy-key.pem
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/hello"]
