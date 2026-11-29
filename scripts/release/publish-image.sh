#!/usr/bin/env bash
# Builds a release image, runs the Trivy gate on it, and pushes that exact
# image (the scanned config digest) to the registry under each given tag.
# Signing and attestations are done afterwards by the workflow, by digest.
#
# Usage: publish-image.sh <name> <dockerfile> <repository> <tag>...
#   name        gate name, as in scripts/security/check.py (e.g. controller)
#   repository  e.g. ghcr.io/yelethe1st/aegis-controller (lowercase)
#
# Prints name=<repository> and digest=sha256:... (appended to $GITHUB_OUTPUT
# when set). Requires a prior `docker login` for the registry.
set -euo pipefail
cd "$(dirname "$0")/../.."

[ "$#" -ge 4 ] || { echo "usage: $0 <name> <dockerfile> <repository> <tag>..." >&2; exit 2; }
name=$1 dockerfile=$2 repo=$3
shift 3
revision=${GITHUB_SHA:-$(git rev-parse HEAD)}
local_ref="aegis-$name:release"

# A single-platform image manifest, no BuildKit attestation index: the pushed
# manifest must reference the config digest the gate scanned, and provenance
# and SBOM attestations are made by the workflow instead.
docker build --provenance=false --sbom=false \
  --label "org.opencontainers.image.revision=$revision" \
  -t "$local_ref" -f "$dockerfile" .

python3 scripts/security/check.py image --image "$local_ref" --name "$name"
gate=.local/security/$name.gate.json
config=$(python3 -c 'import json,sys; g=json.load(open(sys.argv[1])); assert g["decision"] == "passed", g["decision"]; print(g["imageConfigDigest"])' "$gate")

for tag in "$@"; do
  docker tag "$local_ref" "$repo:$tag"
  docker push --quiet "$repo:$tag" >/dev/null
done

# The registry digest of what was pushed, then a fail-closed check that the
# registry's manifest points at the scanned config.
digest=$(docker buildx imagetools inspect "$repo:$1" --format '{{json .Manifest}}' |
  python3 -c 'import json,sys; print(json.load(sys.stdin)["digest"])')
docker buildx imagetools inspect --raw "$repo@$digest" | python3 -c '
import json, sys
m = json.load(sys.stdin)
want, kind = sys.argv[1], m.get("mediaType")
if kind not in ("application/vnd.oci.image.manifest.v1+json",
                "application/vnd.docker.distribution.manifest.v2+json"):
    sys.exit("expected a single image manifest, got %s" % kind)
got = m["config"]["digest"]
if got != want:
    sys.exit("pushed config %s is not the scanned config %s" % (got, want))
' "$config"
for tag in "${@:2}"; do
  got=$(docker buildx imagetools inspect "$repo:$tag" --format '{{json .Manifest}}' |
    python3 -c 'import json,sys; print(json.load(sys.stdin)["digest"])')
  [ "$got" = "$digest" ] || { echo "tag $tag resolved to $got, not $digest" >&2; exit 1; }
done

echo "PASS published $repo@$digest (config $config, tags: $*)"
{ echo "name=$repo"; echo "digest=$digest"; } | tee -a "${GITHUB_OUTPUT:-/dev/null}"
