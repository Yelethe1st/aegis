FROM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
WORKDIR /src
COPY examples/probe/main.go .
RUN CGO_ENABLED=0 go build -trimpath -o /probe main.go
FROM scratch
COPY --from=build /probe /probe
USER 10001:10001
ENTRYPOINT ["/probe"]
CMD ["hold"]
