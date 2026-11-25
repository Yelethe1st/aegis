#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
version=0.76.2
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=macOS-ARM64; sha=ae7ea358326960406b703c77b2ac490190797d80b306b5b50c2a27221da0a5b8 ;;
  Darwin-x86_64) platform=macOS-64bit; sha=e08bb9ea449ecf66c6bfb03cbb8697c503ff33d35fc585c9747e3eaeb7ed4c7b ;;
  Linux-aarch64|Linux-arm64) platform=Linux-ARM64; sha=ab9d51f86e6a5fb936f605faff6b593ac51bc378fff4d3e8b9d58358b9c367c3 ;;
  Linux-x86_64) platform=Linux-64bit; sha=bc0fc726e017b8927a62b2d3531d7a84ee01769daf5c99ed866dced54089fdbf ;;
  *) echo 'Supported scanner hosts: macOS/Linux, arm64/x86_64' >&2; exit 1 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/aquasecurity/trivy/releases/download/v$version/trivy_${version}_${platform}.tar.gz" -o "$work/trivy.tar.gz"
actual=$(shasum -a 256 "$work/trivy.tar.gz" | awk '{print $1}')
[ "$actual" = "$sha" ] || { echo 'Trivy archive checksum mismatch' >&2; exit 1; }
tar -xzf "$work/trivy.tar.gz" -C "$work" trivy
mkdir -p bin
install -m 755 "$work/trivy" bin/trivy
bin/trivy --version
