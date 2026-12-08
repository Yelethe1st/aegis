#!/usr/bin/env bash
# Installs the Kind lab's secrets stage (ADR 0016) from pinned, checksummed
# charts (deploy/secrets/release.env): the External Secrets Operator,
# hardened (deploy/secrets/external-secrets-values.yaml), and a dev-mode Vault
# standing in for the cloud secret store. Configures Vault's Kubernetes auth
# with one role and policy per tenant, applies the tenants' SecretStores
# (config/secrets/kind), then restarts the Aegis controller so it starts
# delivering secrets. Lab only: every call names the kind-aegis context.
# Prints no secret value.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum openssl; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
./scripts/monitoring/install-helm.sh >/dev/null
k() { kubectl --context kind-aegis "$@"; }
k get deployment/aegis-controller -n aegis-system >/dev/null

# shellcheck source=../deploy/secrets/release.env
. deploy/secrets/release.env
work=$(mktemp -d)
chmod 700 "$work"
trap 'rm -rf "$work"' EXIT
fetch() { # url sha256 output
  curl --fail --silent --show-error --location --retry 3 "$1" -o "$3"
  [ "$(shasum -a 256 "$3" | awk '{print $1}')" = "$2" ] || { echo "checksum mismatch: $1" >&2; exit 1; }
}
images_in() { # manifest: every container image, quotes stripped; the CRD schemas' value-less "image:" keys skipped
  awk '($1 == "image:" && NF == 2) || ($1 == "-" && $2 == "image:" && NF == 3) {print $NF}' "$1" | tr -d '"' | sort -u
}
k apply -f deploy/secrets/namespaces.yaml

echo '--- External Secrets Operator'
fetch "https://github.com/external-secrets/external-secrets/releases/download/helm-chart-$EXTERNAL_SECRETS_CHART_VERSION/external-secrets-$EXTERNAL_SECRETS_CHART_VERSION.tgz" "$EXTERNAL_SECRETS_CHART_SHA256" "$work/eso.tgz"
eso=(helm --kube-context kind-aegis --namespace external-secrets)
"${eso[@]}" template external-secrets "$work/eso.tgz" -f deploy/secrets/external-secrets-values.yaml > "$work/eso.yaml"
# shellcheck disable=SC2046 # one image reference per word
./scripts/kind-preload.sh $(images_in "$work/eso.yaml")
"${eso[@]}" upgrade --install external-secrets "$work/eso.tgz" -f deploy/secrets/external-secrets-values.yaml --wait --timeout 5m

echo '--- Vault (dev mode)'
fetch "https://helm.releases.hashicorp.com/vault-$VAULT_CHART_VERSION.tgz" "$VAULT_CHART_SHA256" "$work/vault.tgz"
# The root token is random, kept in a Secret so reruns keep it, and handed to
# Helm in a private values file: never on a command line or in the output.
if ! k -n vault get secret vault-dev-root-token >/dev/null 2>&1; then
  openssl rand -hex 24 | tr -d '\n' | k -n vault create secret generic vault-dev-root-token --from-file=token=/dev/stdin >/dev/null
fi
token=$(k -n vault get secret vault-dev-root-token -o jsonpath='{.data.token}' | base64 -d)
printf 'server:\n  dev:\n    devRootToken: "%s"\n' "$token" > "$work/token.yaml"
unset token
vault=(helm --kube-context kind-aegis --namespace vault)
"${vault[@]}" template vault "$work/vault.tgz" -f deploy/secrets/vault-values.yaml > "$work/vault.yaml"
[ "$(images_in "$work/vault.yaml")" = "$VAULT_IMAGE" ] || { echo "the Vault chart renders $(images_in "$work/vault.yaml"), not $VAULT_IMAGE" >&2; exit 1; }
./scripts/kind-preload.sh "$VAULT_IMAGE"
"${vault[@]}" upgrade --install vault "$work/vault.tgz" -f deploy/secrets/vault-values.yaml -f "$work/token.yaml" --wait --timeout 5m
# The chart's StatefulSet uses the OnDelete strategy, which rollout status
# does not support: wait for the Pod instead. kubectl wait fails at once on a
# Pod that does not exist yet, so first wait for the StatefulSet to create it.
for _ in $(seq 60); do
  k -n vault get pod/vault-0 >/dev/null 2>&1 && break
  sleep 2
done
k -n vault wait --for=condition=Ready pod/vault-0 --timeout=300s

# Configured on every run: a dev-mode Vault forgets everything when its Pod
# restarts. Each tenant's role accepts only the namespace's aegis-secrets
# ServiceAccount, with the vault audience, and its policy reads only the
# tenant's own prefix.
tenants=$(k get namespaces -l platform.aegishq.dev/tenant -o jsonpath='{.items[*].metadata.name}')
[ -n "$tenants" ] || { echo 'no tenant namespaces (label platform.aegishq.dev/tenant)' >&2; exit 1; }
k -n vault exec -i vault-0 -- sh -s -- "$tenants" <<'SH'
set -eu
export VAULT_TOKEN="$VAULT_DEV_ROOT_TOKEN_ID"
vault auth list -format=json | grep -q '"kubernetes/"' || vault auth enable kubernetes >/dev/null
# In the cluster, Vault reviews tokens with its own ServiceAccount, which the
# chart binds to system:auth-delegator.
vault write auth/kubernetes/config kubernetes_host=https://kubernetes.default.svc:443 >/dev/null
for t in $1; do
  printf 'path "secret/data/%s/*" { capabilities = ["read"] }\n' "$t" | vault policy write "tenant-$t" - >/dev/null
  vault write "auth/kubernetes/role/$t" bound_service_account_names=aegis-secrets \
    bound_service_account_namespaces="$t" audience=vault token_policies="tenant-$t" token_ttl=10m >/dev/null
  echo "Vault role $t: secret/$t/*"
done
SH

echo '--- tenant secret stores'
# The operator's webhook validates SecretStores; retry while it starts.
for i in $(seq 30); do
  k apply --server-side --field-manager=aegis-bootstrap -k config/secrets/kind >/dev/null 2>&1 && break
  [ "$i" = 30 ] && k apply --server-side --field-manager=aegis-bootstrap -k config/secrets/kind
  sleep 5
done
for t in $tenants; do
  k -n "$t" wait --for=condition=Ready secretstore/aegis --timeout=120s
done

k -n aegis-system rollout restart deployment/aegis-controller
k -n aegis-system rollout status deployment/aegis-controller --timeout=180s
echo 'Ready. Applications can now list secrets in spec.secrets: docs/secrets.md'
