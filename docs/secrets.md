# Secrets

An application lists the secrets it needs, by name, and Aegis mounts each one
in its Pods as read-only files. The values live in the tenant's secret store,
never in Git or in the declaration ([ADR 0016](adr/0016-secrets-and-workload-identity.md)).
The cluster must run the External Secrets Operator and a store for each
tenant. In the Kind lab that is `make secrets-up`, with Vault as the store.
On EKS it is AWS Secrets Manager.

```yaml
apiVersion: platform.aegishq.dev/v1alpha1
kind: PlatformApplication
metadata:
  name: orders
  namespace: team-orders
spec:
  image: ghcr.io/yelethe1st/orders@sha256:...
  secrets:
    - name: db
```

- `db` is read from the tenant's store as `team-orders/db`. Each of its keys
  becomes a file: a key `password` is
  `/var/run/secrets/aegis/db/password`.
- Names are lowercase DNS labels of at most 56 characters, at most 10 per
  application.
- A tenant's store can read only that tenant's own secrets. A name another
  tenant uses is simply not found.
- The application is `Ready` only once every secret has been read. If the
  store refuses one, or it doesn't exist, the application is
  `ReconcileFailed`, and the message names the secret and gives the store's
  reason.

## Putting a value in the store

The platform team, or whoever owns the tenant's secrets, writes them in the
store. Developers can't write Kubernetes Secrets, and a value never goes
through Git.

In the Kind lab, as a cluster administrator:

```sh
kubectl --context kind-aegis -n vault exec -i vault-0 -- \
  sh -c 'VAULT_TOKEN="$VAULT_DEV_ROOT_TOKEN_ID" vault kv put -mount=secret team-orders/db password=-' < password.txt
```

`password=-` reads the value from standard input, so it never appears in a
command line or the shell history.

On EKS, create a Secrets Manager secret named `team-orders/db`, with one
JSON key per file:

```sh
aws secretsmanager create-secret --name team-orders/db --secret-string file://db.json
```

## Rotation

Write a new value to the store. The operator re-reads every secret on an
interval: one hour by default, 15 seconds in the Kind lab. The kubelet then
updates the files in the running Pods within about a minute, without
restarting them. The application must read the file again, not only at
start-up, to use the new value.

## Identity

Every application's Pods run as a ServiceAccount of their own, named after
the application, with no API token mounted. On EKS, this is the identity an
EKS Pod Identity association can give AWS permissions to. So an application
can't be named after a ServiceAccount that already exists in its namespace,
such as `default` or `developer`.

## What tenants can see

```sh
kubectl -n team-orders get externalsecrets
kubectl -n team-orders describe externalsecret orders.db
```

Developers can read the ExternalSecrets Aegis creates and the tenant's
`aegis` SecretStore, but not change them or create their own. They can't read
the Secrets: only the application's Pods mount them.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| `Secrets need the External Secrets Operator ...` | The cluster has no ExternalSecret CRD, or the controller lacks `--secret-store`. After installing the operator, restart the controller. |
| `Waiting for secret db to sync` | `kubectl -n <tenant> get secretstore aegis`: the store must be `Ready`. Check the operator's logs in `external-secrets`. |
| `Secret db could not be read from the secret store` | The secret is missing under the tenant's prefix, or the store's identity may not read it. The ExternalSecret's Events give the store's error. |
| Pods stuck in `ContainerCreating` | The Secret was not written yet. The application's Ready message says which secret is waiting. |
