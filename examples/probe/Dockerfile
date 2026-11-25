FROM golang:1.26.11@sha256:4165ee6bf3b7811fd7b40373290405c83d0167dcb87ee5f29c427cdcef45ff8f AS build
WORKDIR /src
COPY examples/probe/main.go .
RUN CGO_ENABLED=0 go build -trimpath -o /probe main.go
FROM scratch
COPY --from=build /probe /probe
USER 10001:10001
ENTRYPOINT ["/probe"]
CMD ["hold"]
