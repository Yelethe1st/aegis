# Deliberately obsolete compiler: negative gate fixture only. NEVER run or deploy.
FROM golang:1.20.0 AS build
WORKDIR /src
COPY examples/hello/main.go .
RUN CGO_ENABLED=0 go build -trimpath -o /hello main.go
FROM scratch
COPY --from=build /hello /hello
USER 10001:10001
ENTRYPOINT ["/hello"]
