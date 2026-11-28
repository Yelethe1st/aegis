#!/usr/bin/env bash
# Installs the checksum-pinned Kyverno CLI into ./bin for `make test-policies`.
# Keep the version equal to the Kyverno release in scripts/install-kyverno.sh.
set -euo pipefail
cd "$(dirname "$0")/../.."
version=v1.20.0
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=darwin_arm64; sha=9f7e537bdf39ff4f1819d978aec791a4dafa1cfd382f75f53baf422702452149 ;;
  Darwin-x86_64) platform=darwin_x86_64; sha=2e31ed3df7fda3252a74c897eb6b7b581e634e0759796b43ce0d2472d7376275 ;;
  Linux-aarch64|Linux-arm64) platform=linux_arm64; sha=7d002205369f8ebb8a5570efb6a1bfc4fa02e67ca74d6d8cf2f27783e0e54759 ;;
  Linux-x86_64) platform=linux_x86_64; sha=06b8f3ca7b5626473be8fb4d343ad54ab84e317142766f72420e7d44b80942e2 ;;
  *) echo 'Supported hosts: macOS/Linux, arm64/x86_64' >&2; exit 1 ;;
esac
installed=$( [ -x bin/kyverno ] && bin/kyverno version 2>/dev/null || true )
case "$installed" in "Version: $version"*) exit 0 ;; esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://github.com/kyverno/kyverno/releases/download/$version/kyverno-cli_${version}_${platform}.tar.gz" -o "$work/kyverno.tar.gz"
actual=$(shasum -a 256 "$work/kyverno.tar.gz" | awk '{print $1}')
[ "$actual" = "$sha" ] || { echo 'Kyverno CLI archive checksum mismatch' >&2; exit 1; }
tar -xzf "$work/kyverno.tar.gz" -C "$work" kyverno
mkdir -p bin
install -m 755 "$work/kyverno" bin/kyverno
bin/kyverno version
