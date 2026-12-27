FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /src
COPY examples/probe/main.go .
RUN CGO_ENABLED=0 go build -trimpath -o /probe main.go
FROM scratch
COPY --from=build /probe /probe
USER 10001:10001
ENTRYPOINT ["/probe"]
CMD ["hold"]
