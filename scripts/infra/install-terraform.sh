#!/usr/bin/env bash
# Installs the pinned Terraform CLI into ./bin. The checksums are copied from
# HashiCorp's published terraform_<version>_SHA256SUMS for this release.
set -euo pipefail
cd "$(dirname "$0")/../.."
version=1.17.2
if [ -x bin/terraform ] && bin/terraform version -json | grep -q "\"terraform_version\": \"$version\""; then
  exit 0
fi
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=darwin_arm64; sha=da0c7ef278a911347862758e7573a5907365e66485c2637cf5c217c5e227992e ;;
  Darwin-x86_64) platform=darwin_amd64; sha=66b472dcc36cf770d83757ed4d002c476174842c05c68637b40a7e99519cf3e1 ;;
  Linux-aarch64|Linux-arm64) platform=linux_arm64; sha=858e08c181a76b6b223e8c767a8e983922eebe2d062db949a2de66ce040c368c ;;
  Linux-x86_64) platform=linux_amd64; sha=e6f16b2f0b137ee5729caa8c4e79a3bae4ee261acd198a1fcfa8584a6296605b ;;
  *) echo 'Supported hosts: macOS/Linux, arm64/x86_64' >&2; exit 1 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://releases.hashicorp.com/terraform/$version/terraform_${version}_${platform}.zip" -o "$work/terraform.zip"
actual=$(shasum -a 256 "$work/terraform.zip" | awk '{print $1}')
[ "$actual" = "$sha" ] || { echo 'Terraform archive checksum mismatch' >&2; exit 1; }
unzip -q "$work/terraform.zip" terraform -d "$work"
mkdir -p bin
install -m 755 "$work/terraform" bin/terraform
bin/terraform version
