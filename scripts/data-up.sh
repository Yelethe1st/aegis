#!/usr/bin/env bash
# Installs the Kind lab's data stage (ADR 0021) from pinned, checksummed
# releases (deploy/data/release.env): CloudNativePG and its Barman Cloud
# plugin, with every image pinned by digest; RustFS as the backup store,
# serving TLS from the lab CA (scripts/cert-manager-up.sh); and, per tenant,
# a bucket, an access key that reaches only that bucket, the ObjectStore
# that uses it, and the databases' egress to the API server and the store.
# Then the databases' metrics and alerts (config/data/monitoring), and
# restarts the Aegis controller so it starts serving databases. Needs make
# monitoring-up. Safe to rerun. Lab only: every call names the kind-aegis context. Prints no
# secret value.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PWD/bin:$PATH"
for tool in docker kind kubectl curl shasum openssl base64; do command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }; done
k() { kubectl --context kind-aegis "$@"; }
k get deployment/aegis-controller -n aegis-system >/dev/null
k -n monitoring get statefulset/prometheus-kube-prometheus-stack-prometheus >/dev/null 2>&1 ||
  { echo 'The platform Prometheus is missing: run make monitoring-up first.' >&2; exit 1; }

./scripts/cert-manager-up.sh

# shellcheck source=../deploy/data/release.env
. deploy/data/release.env
work=$(mktemp -d)
chmod 700 "$work"
trap 'rm -rf "$work"' EXIT
fetch() { # url sha256 output
  curl --fail --silent --show-error --location --retry 3 "$1" -o "$3"
  [ "$(shasum -a 256 "$3" | awk '{print $1}')" = "$2" ] || { echo "checksum mismatch: $1" >&2; exit 1; }
}
tenants=$(k get namespaces -l platform.aegishq.dev/tenant -o jsonpath='{.items[*].metadata.name}')
[ -n "$tenants" ] || { echo 'no tenant namespaces (label platform.aegishq.dev/tenant)' >&2; exit 1; }

./scripts/kind-preload.sh "$CNPG_IMAGE" "$BARMAN_CLOUD_IMAGE" "$BARMAN_CLOUD_SIDECAR_IMAGE" "$POSTGRES_IMAGE" "$RUSTFS_IMAGE" "$RUSTFS_CLI_IMAGE"

echo '--- CloudNativePG'
mkdir "$work/cnpg"
fetch "https://github.com/cloudnative-pg/cloudnative-pg/releases/download/v$CNPG_VERSION/cnpg-$CNPG_VERSION.yaml" "$CNPG_MANIFEST_SHA256" "$work/cnpg/cnpg.yaml"
# The operator runs, and copies into every database Pod, its own image by
# digest: the tenant image policy admits nothing else. The test ops fail the
# patch, instead of editing the wrong field, if the manifest's layout moves.
cat > "$work/cnpg/kustomization.yaml" <<EOF
resources: [cnpg.yaml]
patches:
  - target: {kind: Deployment, name: cnpg-controller-manager}
    patch: |-
      - {op: test, path: /spec/template/spec/containers/0/env/0/name, value: OPERATOR_IMAGE_NAME}
      - {op: replace, path: /spec/template/spec/containers/0/env/0/value, value: "$CNPG_IMAGE"}
      - {op: replace, path: /spec/template/spec/containers/0/image, value: "$CNPG_IMAGE"}
      - {op: replace, path: /spec/template/spec/containers/0/imagePullPolicy, value: IfNotPresent}
EOF
k kustomize "$work/cnpg" | k apply --server-side --force-conflicts --field-manager=aegis-bootstrap -f - >/dev/null
k wait --for=condition=Established --timeout=120s crd/clusters.postgresql.cnpg.io crd/scheduledbackups.postgresql.cnpg.io crd/backups.postgresql.cnpg.io
k -n cnpg-system rollout status deployment/cnpg-controller-manager --timeout=300s

echo '--- Barman Cloud plugin'
mkdir "$work/plugin"
fetch "https://github.com/cloudnative-pg/plugin-barman-cloud/releases/download/$BARMAN_CLOUD_VERSION/manifest.yaml" "$BARMAN_CLOUD_MANIFEST_SHA256" "$work/plugin/plugin.yaml"
sidecar=$(printf '%s' "$BARMAN_CLOUD_SIDECAR_IMAGE" | base64 | tr -d '\n')
cat > "$work/plugin/kustomization.yaml" <<EOF
resources: [plugin.yaml]
patches:
  - target: {kind: Deployment, name: barman-cloud}
    patch: |-
      - {op: test, path: /spec/template/spec/containers/0/name, value: barman-cloud}
      - {op: replace, path: /spec/template/spec/containers/0/image, value: "$BARMAN_CLOUD_IMAGE"}
      - {op: add, path: /spec/template/spec/containers/0/imagePullPolicy, value: IfNotPresent}
  # The sidecar the plugin injects into database Pods, by digest.
  - target: {kind: Secret, name: plugin-barman-cloud-.*}
    patch: |-
      - {op: replace, path: /data/SIDECAR_IMAGE, value: "$sidecar"}
EOF
# cert-manager's webhook validates the plugin's certificates; retry while
# it settles after a fresh install.
for i in $(seq 30); do
  k kustomize "$work/plugin" | k apply --server-side --force-conflicts --field-manager=aegis-bootstrap -f - >/dev/null 2>&1 && break
  [ "$i" = 30 ] && k kustomize "$work/plugin" | k apply --server-side --force-conflicts --field-manager=aegis-bootstrap -f -
  sleep 5
done
k wait --for=condition=Established --timeout=120s crd/objectstores.barmancloud.cnpg.io
k -n cnpg-system rollout status deployment/barman-cloud --timeout=300s

echo '--- backup store (RustFS)'
k apply --server-side --field-manager=aegis-bootstrap -f - >/dev/null <<'EOF'
apiVersion: v1
kind: Namespace
metadata:
  name: aegis-backups
  labels:
    app.kubernetes.io/part-of: aegis
    pod-security.kubernetes.io/enforce: restricted
EOF
random_secret() { openssl rand -hex 20 | tr -d '\n'; }
# Root credentials: random, kept in a Secret so reruns keep them, never on
# a command line or in the output.
if ! k -n aegis-backups get secret rustfs-root >/dev/null 2>&1; then
  printf 'aegis-backups-root' > "$work/access-key"
  random_secret > "$work/secret-key"
  k -n aegis-backups create secret generic rustfs-root --from-file=access-key="$work/access-key" --from-file=secret-key="$work/secret-key" >/dev/null
fi
ca=$(k -n cert-manager get secret aegis-lab-ca -o jsonpath='{.data.ca\.crt}' | base64 -d)
[ -n "$ca" ] || { echo 'the lab CA has no ca.crt' >&2; exit 1; }
printf '%s\n' "$ca" > "$work/ca.crt"
# Each tenant's key, in its own namespace for its ObjectStore, labelled so
# database Pods reload it, and a copy for the setup Pod. Tenants cannot read
# Secrets (config/tenants).
for t in $tenants; do
  if ! k -n "$t" get secret backups-credentials >/dev/null 2>&1; then
    printf '%s-backups' "$t" > "$work/id"
    random_secret > "$work/key"
    k -n "$t" create secret generic backups-credentials --from-file=ACCESS_KEY_ID="$work/id" --from-file=ACCESS_SECRET_KEY="$work/key" >/dev/null
  fi
  k -n "$t" label secret backups-credentials cnpg.io/reload= --overwrite >/dev/null
  k -n "$t" create secret generic backups-ca --from-file=ca.crt="$work/ca.crt" --dry-run=client -o yaml |
    k label --local -f - cnpg.io/reload= -o yaml | k apply --server-side --field-manager=aegis-bootstrap -f - >/dev/null
  k -n "$t" get secret backups-credentials -o jsonpath='{.data.ACCESS_KEY_ID}' | base64 -d > "$work/id"
  k -n "$t" get secret backups-credentials -o jsonpath='{.data.ACCESS_SECRET_KEY}' | base64 -d > "$work/key"
  k -n aegis-backups create secret generic "tenant-$t" --from-file=ACCESS_KEY_ID="$work/id" --from-file=ACCESS_SECRET_KEY="$work/key" --dry-run=client -o yaml |
    k apply --server-side --field-manager=aegis-bootstrap -f - >/dev/null
  rm -f "$work/id" "$work/key"
done
k apply --server-side --field-manager=aegis-bootstrap -k config/data/kind >/dev/null
k -n aegis-backups wait --for=condition=Ready certificate/rustfs --timeout=180s
k -n aegis-backups rollout status deployment/rustfs --timeout=300s

echo '--- buckets and keys'
# One bucket per tenant, and a key whose policy reaches only that bucket.
# The setup Pod reads the credentials from mounted Secrets.
projections=''
for t in $tenants; do
  projections+="
          - secret: {name: tenant-$t, items: [{key: ACCESS_KEY_ID, path: $t/id}, {key: ACCESS_SECRET_KEY, path: $t/key}]}"
done
k -n aegis-backups delete pod rustfs-setup --ignore-not-found --wait >/dev/null
k apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: rustfs-setup
  namespace: aegis-backups
  labels: {app.kubernetes.io/name: rustfs-setup}
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 10001
    runAsGroup: 10001
    seccompProfile: {type: RuntimeDefault}
  containers:
    - name: setup
      image: $RUSTFS_CLI_IMAGE
      imagePullPolicy: IfNotPresent
      command: [sh, -ceu]
      args:
        - |
          export HOME=/tmp
          rc alias set lab https://rustfs.aegis-backups.svc:9000 "\$(cat /root-credentials/access-key)" "\$(cat /root-credentials/secret-key)" --ca-bundle /ca/ca.crt -q
          for dir in /tenants/*/; do
            t=\$(basename "\$dir")
            bucket="backups-\$t"
            rc bucket create "lab/\$bucket" --ignore-existing -q
            cat > /tmp/policy.json <<POLICY
          {"Version": "2012-10-17", "Statement": [
            {"Effect": "Allow", "Action": ["s3:GetBucketLocation", "s3:ListBucket"], "Resource": ["arn:aws:s3:::\$bucket"]},
            {"Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"], "Resource": ["arn:aws:s3:::\$bucket/*"]}
          ]}
          POLICY
            rc admin policy create lab "tenant-\$t" /tmp/policy.json -q
            rc admin user add lab "\$(cat "\$dir/id")" "\$(cat "\$dir/key")" -q
            rc admin policy attach lab "tenant-\$t" --user "\$(cat "\$dir/id")" -q
            echo "bucket \$bucket: key \$(cat "\$dir/id") limited to it"
          done
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities: {drop: [ALL]}
      resources:
        requests: {cpu: 10m, memory: 32Mi}
        limits: {cpu: 500m, memory: 128Mi}
      volumeMounts:
        - {name: root-credentials, mountPath: /root-credentials, readOnly: true}
        - {name: tenants, mountPath: /tenants, readOnly: true}
        - {name: ca, mountPath: /ca, readOnly: true}
        - {name: tmp, mountPath: /tmp}
  volumes:
    - name: root-credentials
      secret: {secretName: rustfs-root}
    - name: tenants
      projected:
        sources:$projections
    - name: ca
      secret: {secretName: rustfs-tls, items: [{key: ca.crt, path: ca.crt}]}
    - {name: tmp, emptyDir: {}}
EOF
k -n aegis-backups wait --for=jsonpath='{.status.phase}'=Succeeded pod/rustfs-setup --timeout=180s ||
  { k -n aegis-backups logs pod/rustfs-setup >&2 || true; exit 1; }
k -n aegis-backups logs pod/rustfs-setup
k -n aegis-backups delete pod rustfs-setup --wait=false >/dev/null

echo '--- database egress'
# Database Pods (instances and their backup and recovery jobs) reach the API
# server, for their instance manager and backup sidecar, and the backup
# store. The API server's addresses depend on the cluster, so this policy is
# generated here, from the kubernetes Service's endpoints, not kept in Git.
apiserver=$(k get endpointslices -n default -l kubernetes.io/service-name=kubernetes -o jsonpath='{range .items[*].endpoints[*]}{.addresses[0]}{"\n"}{end}' | sort -u)
port=$(k get endpointslices -n default -l kubernetes.io/service-name=kubernetes -o jsonpath='{.items[0].ports[0].port}')
[ -n "$apiserver" ] && [ -n "$port" ] || { echo 'cannot find the API server endpoints' >&2; exit 1; }
for t in $tenants; do
  blocks=''
  for ip in $apiserver; do blocks+="
        - ipBlock: {cidr: $ip/32}"; done
  k apply --server-side --field-manager=aegis-bootstrap -f - >/dev/null <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: database-egress, namespace: $t}
spec:
  podSelector:
    matchExpressions: [{key: cnpg.io/cluster, operator: Exists}]
  policyTypes: [Egress]
  egress:
    - to:$blocks
      ports:
        - {protocol: TCP, port: $port}
    - to:
        - namespaceSelector:
            matchLabels: {kubernetes.io/metadata.name: aegis-backups}
          podSelector:
            matchLabels: {app.kubernetes.io/name: rustfs}
      ports:
        - {protocol: TCP, port: 9000}
EOF
  echo "database egress for $t: API server $(echo "$apiserver" | tr '\n' ' ')port $port, backup store"
done

k apply --server-side --field-manager=aegis-bootstrap -k config/data/monitoring

k -n aegis-system rollout restart deployment/aegis-controller
k -n aegis-system rollout status deployment/aegis-controller --timeout=180s
echo 'Ready. Applications can now ask for spec.database: docs/databases.md'
