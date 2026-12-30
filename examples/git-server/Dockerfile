FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
RUN apk add --no-cache git git-daemon
USER 10001:10001
EXPOSE 9418
ENTRYPOINT ["git", "daemon", "--reuseaddr", "--base-path=/git", "--export-all", "--listen=0.0.0.0", "--port=9418", "/git"]
