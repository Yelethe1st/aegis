#!/usr/bin/env bash
# Builds a multi-platform release image, runs the Trivy gate on every
# platform, and publishes exactly the scanned images: one image manifest per
# platform (the scanned config digest) under a multi-platform index that
# carries each given tag. Signing and attestations are done afterwards by the
# workflow, by digest.
#
# Usage: publish-image.sh <name> <dockerfile> <repository> <tag>...
#   name        gate name, as in scripts/security/check.py (e.g. controller);
#               each platform is gated as <name>-<arch>
#   repository  e.g. ghcr.io/yelethe1st/aegis-controller (lowercase)
#   PLATFORMS   environment, default "linux/amd64 linux/arm64"
#
# Each platform image is also pushed as <first tag>-<arch>. Prints
# name=<repository>, digest=<index digest> and digest_<arch>=<manifest digest>
# for each platform (appended to $GITHUB_OUTPUT when set); the gate's SBOM for
# a platform is .local/security/<name>-<arch>.cdx.json. Requires a prior
# `docker login` for the registry.
set -euo pipefail
cd "$(dirname "$0")/../.."

[ "$#" -ge 4 ] || { echo "usage: $0 <name> <dockerfile> <repository> <tag>..." >&2; exit 2; }
name=$1 dockerfile=$2 repo=$3
shift 3
revision=${GITHUB_SHA:-$(git rev-parse HEAD)}
read -r -a platforms <<<"${PLATFORMS:-linux/amd64 linux/arm64}"

manifest_digest() {
  docker buildx imagetools inspect "$1" --format '{{json .Manifest}}' |
    python3 -c 'import json,sys; print(json.load(sys.stdin)["digest"])'
}

outputs=() refs=() expected=()
for platform in "${platforms[@]}"; do
  arch=${platform#linux/}
  [[ "$platform" =~ ^linux/(amd64|arm64)$ ]] || { echo "unsupported platform $platform" >&2; exit 2; }
  local_ref="aegis-$name:release-$arch"
  # A single-platform image manifest, no BuildKit attestation index: the
  # pushed manifest must reference the config digest the gate scanned, and
  # provenance and SBOM attestations are made by the workflow instead.
  docker buildx build --platform "$platform" --provenance=false --sbom=false --load \
    --label "org.opencontainers.image.revision=$revision" \
    -t "$local_ref" -f "$dockerfile" .

  python3 scripts/security/check.py image --image "$local_ref" --name "$name-$arch"
  config=$(python3 -c '
import json, sys
g = json.load(open(sys.argv[1]))
assert g["decision"] == "passed", g["decision"]
assert g["architecture"] == sys.argv[2], "gate scanned %s, not %s" % (g["architecture"], sys.argv[2])
print(g["imageConfigDigest"])' ".local/security/$name-$arch.gate.json" "$arch")

  docker tag "$local_ref" "$repo:$1-$arch"
  docker push --quiet "$repo:$1-$arch" >/dev/null
  digest=$(manifest_digest "$repo:$1-$arch")
  # Fail closed unless the registry's manifest is one image for this platform
  # whose config is the one the gate scanned.
  docker buildx imagetools inspect --raw "$repo@$digest" | python3 -c '
import json, sys
m = json.load(sys.stdin)
if m.get("mediaType") not in ("application/vnd.oci.image.manifest.v1+json",
                              "application/vnd.docker.distribution.manifest.v2+json"):
    sys.exit("expected a single image manifest, got %s" % m.get("mediaType"))
if m["config"]["digest"] != sys.argv[1]:
    sys.exit("pushed config %s is not the scanned config %s" % (m["config"]["digest"], sys.argv[1]))
' "$config"
  refs+=("$repo@$digest")
  expected+=("$digest=$platform")
  outputs+=("digest_$arch=$digest")
  echo "PASS pushed $platform $repo@$digest (config $config)"
done

tag_args=()
for tag in "$@"; do tag_args+=(--tag "$repo:$tag"); done
docker buildx imagetools create "${tag_args[@]}" "${refs[@]}"
index=$(manifest_digest "$repo:$1")
# Fail closed unless the index lists exactly the verified platform manifests.
docker buildx imagetools inspect --raw "$repo@$index" | python3 -c '
import json, sys
m = json.load(sys.stdin)
if m.get("mediaType") not in ("application/vnd.oci.image.index.v1+json",
                              "application/vnd.docker.distribution.manifest.list.v2+json"):
    sys.exit("expected an image index, got %s" % m.get("mediaType"))
got = {d["digest"]: "%s/%s" % (d["platform"]["os"], d["platform"]["architecture"]) for d in m["manifests"]}
want = dict(e.split("=", 1) for e in sys.argv[1:])
if len(m["manifests"]) != len(want) or got != want:
    sys.exit("index lists %s, want %s" % (got, want))
' "${expected[@]}"
for tag in "${@:2}"; do
  got=$(manifest_digest "$repo:$tag")
  [ "$got" = "$index" ] || { echo "tag $tag resolved to $got, not $index" >&2; exit 1; }
done

echo "PASS published $repo@$index (${platforms[*]}; tags: $*)"
{ echo "name=$repo"; echo "digest=$index"; printf '%s\n' "${outputs[@]}"; } | tee -a "${GITHUB_OUTPUT:-/dev/null}"
