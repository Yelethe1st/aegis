FROM golang:1.27.3@sha256:e519d3b0a5b285e5aa53ab9eef02bc6bbb9cb04608389b743a136a9ce75f0d1e AS build
WORKDIR /src
COPY examples/hello/main.go .
RUN CGO_ENABLED=0 go build -trimpath -o /hello main.go
FROM scratch
COPY --from=build /hello /hello
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/hello"]
