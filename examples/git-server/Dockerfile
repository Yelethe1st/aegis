FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
RUN apk add --no-cache git git-daemon
USER 10001:10001
EXPOSE 9418
ENTRYPOINT ["git", "daemon", "--reuseaddr", "--base-path=/git", "--export-all", "--listen=0.0.0.0", "--port=9418", "/git"]
