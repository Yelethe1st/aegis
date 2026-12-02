#!/usr/bin/env bash
# Installs the pinned promtool (from the Prometheus release archive) into
# ./bin, for `promtool check rules` and `promtool test rules`. The checksums
# are copied from the release's sha256sums.txt.
set -euo pipefail
cd "$(dirname "$0")/../.."
version=3.15.1
if [ -x bin/promtool ] && bin/promtool --version 2>&1 | grep -q "version $version "; then
  exit 0
fi
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=darwin-arm64; sha=0d4d3d9837d27e4fcd0bd16d115b1b8d6732a4bf3e69107f1190d9ef653ae471 ;;
  Darwin-x86_64) platform=darwin-amd64; sha=c89fcb30045d8c394c9d93e96cbbee3aaf2448a48326b417e811eb4e528edf88 ;;
  Linux-aarch64|Linux-arm64) platform=linux-arm64; sha=ceb6d21493c37ca0b4513b147642797c68cf39a0f50a444d50e1e80c74f21b26 ;;
  Linux-x86_64) platform=linux-amd64; sha=6a726885328ad9efebbf36e876ce2fb6225468a71fd1e7ce3ba666d5f4d97a84 ;;
  *) echo 'Supported hosts: macOS/Linux, arm64/x86_64' >&2; exit 1 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
name="prometheus-$version.$platform"
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/prometheus/prometheus/releases/download/v$version/$name.tar.gz" -o "$work/prometheus.tar.gz"
actual=$(shasum -a 256 "$work/prometheus.tar.gz" | awk '{print $1}')
[ "$actual" = "$sha" ] || { echo 'Prometheus archive checksum mismatch' >&2; exit 1; }
tar -xzf "$work/prometheus.tar.gz" -C "$work" "$name/promtool"
mkdir -p bin
install -m 755 "$work/$name/promtool" bin/promtool
bin/promtool --version | head -1
