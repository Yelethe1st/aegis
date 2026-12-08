#!/usr/bin/env bash
# Pulls images on the host, retrying transient registry failures, and loads
# them into the aegis Kind cluster's nodes, so Pods that use them start
# without pulling from a registry inside the cluster. If Docker can't export
# the node's platform alone, each node pulls the image itself, with the same
# retries. The Pods must not use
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
  # A reference pinned by digest (repo:tag@sha256:…, as the OpenCost chart
  # uses) is saved without its name, so Kind would import it unnamed and the
  # kubelet could not find it. Those go to the per-node pull below, which
  # stores them by digest.
  if [[ "$image" != *@sha256:* ]] && {
    docker save --platform "$platform" -o "$work/image.tar" "$image" 2>/dev/null ||
      { ! docker save --help | grep -q -- --platform && docker save -o "$work/image.tar" "$image"; }
  }; then
    kind load image-archive --name "$cluster" "$work/image.tar"
    echo "preloaded $image ($platform)"
    continue
  fi
  # Docker 28 refuses --platform for some indexes (seen with
  # quay.io/prometheus/prometheus), and the whole index can't be imported
  # without every platform's layers. Pull on each node instead, with the
  # same retries.
  for node in $(kind get nodes --name "$cluster"); do
    for attempt in 1 2 3 4 5; do
      docker exec "$node" crictl pull "$image" >/dev/null && break
      [ "$attempt" -lt 5 ] || { echo "could not pull $image on $node after $attempt attempts" >&2; exit 1; }
      echo "pull of $image on $node failed (attempt $attempt); retrying" >&2
      sleep $((attempt * 10))
    done
  done
  echo "pulled $image on each node ($platform)"
done
