#!/usr/bin/env bash
# Promotion gate for the GitOps environments (ADR 0010). Fails unless:
#
# 1. every PlatformApplication in gitops/environments/<env> passes the same
#    Kyverno policies that admit it in that environment's cluster: the image
#    rules from config/overlays/<cluster>/policies and the tenant's
#    aegis-signed-applications policy from config/tenants, which verifies the
#    team's keyless signature against GHCR and public Sigstore;
# 2. every prod image was declared for the same team in dev first, in the
#    current tree or anywhere in dev's Git history.
#
# Needs network access (GHCR, Sigstore) and full Git history.
set -euo pipefail
cd "$(dirname "$0")/../.."
export PATH="$PWD/bin:$PATH"
crd=config/crd/platform.aegishq.dev_platformapplications.yaml
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

[ "$(git rev-parse --is-shallow-repository)" = false ] ||
  { echo 'check-promotion needs full Git history (actions/checkout fetch-depth: 0)' >&2; exit 1; }

images() { awk '$1 == "image:" {print $2}' "$1"; }

failed=0
for env in dev prod; do
  case "$env" in dev) cluster=kind ;; prod) cluster=eks ;; esac
  kubectl kustomize "config/overlays/$cluster/policies" > "$work/$env-policies.yaml"
  for dir in gitops/environments/"$env"/team-*/; do
    team=$(basename "$dir")
    rendered=$work/$env-$team.yaml
    # Argo CD reads each tenant directory as plain manifests (one file per
    # declaration), so the gate reads the same files.
    for f in "$dir"*.yaml; do cat "$f"; echo ---; done > "$rendered"
    apps=$(grep -c '^kind: PlatformApplication$' "$rendered" || true)
    [ "$apps" -gt 0 ] || { echo "FAIL $env/$team declares no PlatformApplication" >&2; failed=1; continue; }
    if grep -E '^  namespace: ' "$rendered" | grep -v -q -x "  namespace: $team"; then
      echo "FAIL $env/$team declares objects outside namespace $team" >&2; failed=1; continue
    fi
    # The tenant's own signed-application policy, as the cluster runs it.
    awk -v RS='\n---\n' -v ORS='\n' '/\n  name: aegis-signed-applications\n/' "config/tenants/$team.yaml" > "$work/$team-signed.yaml"
    grep -q 'name: aegis-signed-applications' "$work/$team-signed.yaml" ||
      { echo "config/tenants/$team.yaml has no aegis-signed-applications policy" >&2; exit 1; }
    # Each application must pass both policies: the image rules and the
    # signature check (which only runs for digest-pinned images).
    if out=$(kyverno apply "$work/$env-policies.yaml" "$work/$team-signed.yaml" --resource "$rendered" \
        --crd-paths "$crd" --values-file config/policies/tests/values.yaml --remove-color 2>&1) &&
      echo "$out" | grep -q -x "pass: $((apps * 2)), fail: 0, warn: 0, error: 0, skip: 0 *"; then
      echo "PASS $env/$team: $apps application(s) admitted by the $cluster policies and $team's signature policy"
    else
      echo "FAIL $env/$team:" >&2
      echo "$out" | grep -v '^\s*$' >&2
      failed=1
    fi
  done
done

# Promotion order: a prod image must have been declared in dev for that team.
for dir in gitops/environments/prod/team-*/; do
  team=$(basename "$dir")
  { images "$work/dev-$team.yaml"
    git log --format= -p -- "gitops/environments/dev/$team/" | awk '$1 == "+" && $2 == "image:" {print $3}'
  } | sort -u > "$work/$team-dev-history"
  for image in $(images "$work/prod-$team.yaml"); do
    if grep -q -x -F "$image" "$work/$team-dev-history"; then
      echo "PASS prod/$team: $image was declared in dev first"
    else
      echo "FAIL prod/$team: $image was never declared in gitops/environments/dev/$team" >&2
      failed=1
    fi
  done
done
exit "$failed"
