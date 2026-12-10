# Your namespace's metrics

The platform Prometheus holds every tenant's metrics. Tenants read their own
through a tenant-scoped API in front of it:
- it checks your token with the cluster's RBAC;
- it then adds your namespace to every query.

You get your namespace's series, including its cost, and nothing else.

Decisions: [ADR 0020](adr/0020-tenant-metrics.md).

## Asking it

The API is the Prometheus HTTP API at `https://prometheus-tenancy.monitoring.svc:8443`,
with one addition: every request names its namespace in a `namespace`
parameter.

```sh
token=$(kubectl -n team-payments create token developer --duration=15m)
curl --cacert ca.crt -H "Authorization: Bearer $token" \
  'https://prometheus-tenancy.monitoring.svc:8443/api/v1/query' \
  --get --data-urlencode 'namespace=team-payments' \
  --data-urlencode 'query=namespace_application:aegis_cost_dollars_per_hour:sum'
```

| Endpoint | Served |
| --- | --- |
| `/api/v1/query`, `/api/v1/query_range` | Yes, GET only |
| `/api/v1/series` | Yes |
| `/api/v1/alerts` | Yes, alerts with your namespace label |
| Labels, rules, targets, status, `/federate` | No |

What you get back:

| Request | Response |
| --- | --- |
| Your namespace | Its series only, whatever the query says |
| A query naming another namespace, such as `{namespace="team-orders"}` | 400: it fails rather than being rewritten |
| No `namespace` parameter | 400 |
| Another tenant's namespace, or yours together with another | 403 |
| A POST query | 403 |
| No token | 401 |

Your `developer` and `assistant` identities can use it. The permission is
`get` on `namespaces/metrics` in your namespace.

## Useful queries

| Question | Query |
| --- | --- |
| Cost per application, dollars an hour | `namespace_application:aegis_cost_dollars_per_hour:sum` |
| Cost of the whole namespace | `namespace:aegis_cost_dollars_per_hour:sum` |
| Memory each container uses | `container_memory_working_set_bytes{container!=""}` |
| CPU each application uses | `sum by (pod) (rate(container_cpu_usage_seconds_total{container!=""}[5m]))` |

Cost is at the prices described in [cost](cost.md). Node and idle cost have
no namespace, so they stay with the platform team.

## For AI assistants

`aegisctl mcp` uses the API for a usage history when given its URL. It
sends the assistant's token over HTTPS only. See [assistant](assistant.md).

```sh
aegisctl mcp --namespace team-payments --kubeconfig assistant.kubeconfig \
  --prometheus-url https://prometheus-tenancy.monitoring.svc:8443 \
  --prometheus-ca-file ca.crt
```

## In the Kind lab

```sh
make local-up monitoring-up cost-up scaling-up tenant-metrics-up
make test-tenant-metrics
```

The API is not exposed outside the cluster in the lab. Reach it from a Pod
in a tenant namespace, or through a port-forward with platform credentials:

```sh
kubectl --context kind-aegis -n monitoring port-forward service/prometheus-tenancy 8443
kubectl --context kind-aegis -n monitoring get secret prometheus-tenancy-tls \
  -o jsonpath='{.data.ca\.crt}' | base64 -d > ca.crt
```

Then use `https://127.0.0.1:8443` with
`--prometheus-tls-server-name prometheus-tenancy.monitoring.svc` for
`aegisctl mcp`, or curl's `--connect-to`.
