#!/usr/bin/env bash
# Installs the pinned GoReleaser into ./bin, which builds and publishes the
# aegisctl release binaries (.goreleaser.yaml). The checksums are copied from
# the release's checksums.txt.
set -euo pipefail
cd "$(dirname "$0")/../.."
version=2.20.3
if [ -x bin/goreleaser ] && bin/goreleaser --version 2>&1 | grep -q "GitVersion:  *$version$"; then
  exit 0
fi
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=Darwin_arm64; sha=c1423474ab35ab6d7669d87d403dc9ddebf6013a11d3de7309ba840765a19af1 ;;
  Darwin-x86_64) platform=Darwin_x86_64; sha=8c7ac7f542f3048b2bd87bb49e2f189174087296beee99aad132d58e49660973 ;;
  Linux-aarch64|Linux-arm64) platform=Linux_arm64; sha=cfce0afc7bcc14447df211cc10c0012cfc395646070bcf23e840b16cbce6d204 ;;
  Linux-x86_64) platform=Linux_x86_64; sha=a36d5d7d07a5e538e052cef2a9f93f1cd4af493cf5a3712b9177c1ebe360f0e7 ;;
  *) echo 'Supported hosts: macOS/Linux, arm64/x86_64' >&2; exit 1 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/goreleaser/goreleaser/releases/download/v$version/goreleaser_$platform.tar.gz" -o "$work/goreleaser.tar.gz"
actual=$(shasum -a 256 "$work/goreleaser.tar.gz" | awk '{print $1}')
[ "$actual" = "$sha" ] || { echo 'GoReleaser archive checksum mismatch' >&2; exit 1; }
tar -xzf "$work/goreleaser.tar.gz" -C "$work" goreleaser
mkdir -p bin
install -m 755 "$work/goreleaser" bin/goreleaser
bin/goreleaser --version | grep GitVersion
