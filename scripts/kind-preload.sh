#!/usr/bin/env bash
# Pulls images on the host, retrying transient registry failures, and loads
# them into the aegis Kind cluster's nodes, so Pods that use them start
# without pulling from a registry inside the cluster. The Pods must not use
# imagePullPolicy: Always (Kind docs, "Loading an image into your cluster").
#
# Usage: scripts/kind-preload.sh IMAGE...
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
cluster=aegis
[ "$#" -gt 0 ] || { echo "usage: $0 IMAGE..." >&2; exit 2; }
case "$(docker exec "$cluster-control-plane" uname -m)" in
  x86_64) platform=linux/amd64 ;;
  aarch64 | arm64) platform=linux/arm64 ;;
  *) echo "unsupported Kind node architecture" >&2; exit 1 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for image in "$@"; do
  for attempt in 1 2 3 4 5; do
    docker pull --quiet --platform "$platform" "$image" >/dev/null && break
    [ "$attempt" -lt 5 ] || { echo "could not pull $image after $attempt attempts" >&2; exit 1; }
    echo "pull of $image failed (attempt $attempt); retrying" >&2
    sleep $((attempt * 10))
  done
  # Save only the node's platform: with Docker's containerd image store, a
  # pulled multi-platform image has only that platform's layers, and saving
  # the whole index fails. Docker before 28 has no --platform and saves the
  # one platform it stores.
  docker save --platform "$platform" -o "$work/image.tar" "$image" 2>/dev/null ||
    docker save -o "$work/image.tar" "$image"
  kind load image-archive --name "$cluster" "$work/image.tar"
  echo "preloaded $image ($platform)"
done
