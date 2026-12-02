#!/usr/bin/env bash
# Installs the pinned Helm CLI into ./bin. The checksums are copied from the
# helm-<version>-<platform>.tar.gz.sha256sum files on get.helm.sh.
set -euo pipefail
cd "$(dirname "$0")/../.."
version=v4.3.1
if [ -x bin/helm ] && [ "$(bin/helm version --template '{{.Version}}')" = "$version" ]; then
  exit 0
fi
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=darwin-arm64; sha=6b4e61c8cd27d99e5a801e63ff25dd5c70b36875c2cd659d3e9ce6b76fc23198 ;;
  Darwin-x86_64) platform=darwin-amd64; sha=34bec4eba761ba5c16d1965ee6b8f5b0abe5993974a802274e2a4f0418893d89 ;;
  Linux-aarch64|Linux-arm64) platform=linux-arm64; sha=8cf8f66ecbc252ac8f7f06cca68aba88508ddfde3a6a34feb1678ad1694b4f88 ;;
  Linux-x86_64) platform=linux-amd64; sha=0403a88ae20913d11b10a2467b50087721fea7581736da6b9d3992f5357fe54b ;;
  *) echo 'Supported hosts: macOS/Linux, arm64/x86_64' >&2; exit 1 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://get.helm.sh/helm-$version-$platform.tar.gz" -o "$work/helm.tar.gz"
actual=$(shasum -a 256 "$work/helm.tar.gz" | awk '{print $1}')
[ "$actual" = "$sha" ] || { echo 'Helm archive checksum mismatch' >&2; exit 1; }
tar -xzf "$work/helm.tar.gz" -C "$work" "$platform/helm"
mkdir -p bin
install -m 755 "$work/$platform/helm" bin/helm
bin/helm version --short
