#!/usr/bin/env bash
# Verifies the keyless Cosign signatures of the CloudNativePG images the
# tenant image policy admits (deploy/data/release.env, ADR 0021): the
# operator image, signed by its release workflow at the release tag, and the
# PostgreSQL image, signed by postgres-containers' build workflow on main.
# Admission checks the pinned digests; this checks, whenever a pin changes,
# that those digests are the ones CloudNativePG signed. The Barman Cloud
# images are not signed (ADR 0021, Deviations). Needs cosign.
set -euo pipefail
cd "$(dirname "$0")/../.."
command -v cosign >/dev/null || { echo 'Missing cosign' >&2; exit 1; }
# shellcheck source=../../deploy/data/release.env
. deploy/data/release.env
issuer=https://token.actions.githubusercontent.com
verify() { # image identity
  cosign verify --certificate-identity "$2" --certificate-oidc-issuer "$issuer" "$1" >/dev/null
  echo "PASS signed by $2: $1"
}
verify "$CNPG_IMAGE" "https://github.com/cloudnative-pg/cloudnative-pg/.github/workflows/release-publish.yml@refs/tags/v$CNPG_VERSION"
verify "$POSTGRES_IMAGE" "https://github.com/cloudnative-pg/postgres-containers/.github/workflows/bake_targets.yml@refs/heads/main"
