FROM alpine:3.22
RUN apk add --no-cache git git-daemon
USER 10001:10001
EXPOSE 9418
ENTRYPOINT ["git", "daemon", "--reuseaddr", "--base-path=/git", "--export-all", "--listen=0.0.0.0", "--port=9418", "/git"]
