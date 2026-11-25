FROM golang:1.27.3@sha256:e519d3b0a5b285e5aa53ab9eef02bc6bbb9cb04608389b743a136a9ce75f0d1e AS build
WORKDIR /src
COPY examples/probe/main.go .
RUN CGO_ENABLED=0 go build -trimpath -o /probe main.go
FROM scratch
COPY --from=build /probe /probe
USER 10001:10001
ENTRYPOINT ["/probe"]
CMD ["hold"]
