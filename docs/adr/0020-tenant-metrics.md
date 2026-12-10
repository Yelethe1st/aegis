# ADR 0020: A tenant-scoped Prometheus API

Status: accepted.

## Context

The platform Prometheus (ADR 0012) holds every tenant's series: cAdvisor
usage, application metrics and, since ADR 0018, cost per namespace and
application. Only the platform team can read it, so two features stopped
short:
- `aegisctl mcp` right-sizing used one metrics-server sample instead of a
  usage history, because a shared Prometheus would show one tenant's
  assistant every tenant's usage (ADR 0017);
- tenants had no view of their own cost (ADR 0018).

Prometheus has no access control of its own. The standard answer in the
Kubernetes ecosystem is two proxies in front of it:
- [kube-rbac-proxy](https://github.com/brancz/kube-rbac-proxy) authenticates
  a bearer token with a TokenReview and authorizes it with a
  SubjectAccessReview, so the cluster's own RBAC decides who reads what;
- [prom-label-proxy](https://github.com/prometheus-community/prom-label-proxy)
  forces a label matcher into every query, so a query returns one tenant's
  series whatever it asks for.

The prom-label-proxy documentation names kube-rbac-proxy as the
authorization step, and describes the combination used here
(`byQueryParameter` rewrites with `-query-param-only`).

## Decision

1. **kube-rbac-proxy and prom-label-proxy in one Pod**
   (`config/tenant-metrics`), in the `monitoring` namespace: kube-rbac-proxy
   v0.23.1 serves TLS on 8443, prom-label-proxy v0.16.2 listens on loopback
   only. Both images are pinned by digest. The Pod meets the restricted
   profile, and only kube-rbac-proxy mounts a service account token.
2. **Access is an RBAC grant per namespace.** Every value of the request's
   `namespace` query parameter must pass a SubjectAccessReview for `get` on
   `namespaces/metrics` in that namespace (kube-rbac-proxy's
   `byQueryParameter` rewrite, as in its own example). A request without
   one is refused. Each tenant's `developer` and `assistant` Roles grant it
   for their own namespace; nothing else in the cluster does. The
   subresource is not served by the API server: it exists only as an RBAC
   permission, which is how kube-rbac-proxy's example uses it.
3. **The authorized namespace is the enforced one.** prom-label-proxy reads
   the same parameter from the URL only (`-query-param-only`) and fails a
   query that names a different namespace (`-error-on-replace`) instead of
   rewriting it silently.
4. **Reads only, on the endpoints the label is enforced on.**
   `--allow-paths` serves `query`, `query_range`, `series` and `alerts`.
   Label, rule, target, status and federation endpoints are not served.
   kube-rbac-proxy maps POST to `create`, which no Role grants, so queries
   are GETs.
5. **Network policy matches.** Only namespaces labelled
   `platform.aegishq.dev/tenant` reach the proxy's port, and the tenants'
   egress allows the proxy Pod only, so a tenant Pod still cannot reach
   Prometheus directly.
6. **TLS from cert-manager.** The proxy's certificate is issued by the lab
   CA. cert-manager and the CA move out of the Gateway stage
   (`scripts/cert-manager-up.sh`, `config/lab-ca`) so both stages share
   them.
7. **`aegisctl mcp` uses it.** `--prometheus-url` sends the kubeconfig's
   credentials over HTTPS only, never over plain HTTP, and names the
   namespace in each query. `--prometheus-ca-file` and
   `--prometheus-tls-server-name` (as in kubectl's `--tls-server-name`)
   verify the server. Right-sizing then uses the 95th percentile over a
   window.

## Deviations

- **Tokens are accepted without a dedicated audience.** kube-rbac-proxy
  recommends `--auth-token-audiences`. The assistant uses one token for the
  API server and the proxy (ADR 0017), and a developer's token comes from
  however the cluster authenticates them; requiring an audience would make
  every caller mint a second token. kube-rbac-proxy's documentation advises
  passing tokens only to a more privileged receiver, or when the token is
  minimal. The assistant's token is read-only, but a developer's can change
  its namespace's applications, so a compromised proxy could replay it
  against the API server. Audience-bound tokens fix that; revisit when
  tenants authenticate through OIDC (roadmap: SSO).
- **One replica in the lab.** The proxy is stateless; production runs two
  with a PodDisruptionBudget.

## Accepted limitations

- prom-label-proxy isolates reads, not writes. A tenant that controlled a
  scrape target's labels could write series into another namespace's
  label. Aegis's scrape configuration is the platform's (config/delivery,
  ADR 0013); tenants cannot create ServiceMonitors.
- Tenants see series with their namespace label only. Cluster-wide series,
  such as node and idle cost, stay with the platform team.
- There is no tenant Grafana. The API is what tenants and their tools use;
  a dashboard through the same proxy is a later step.
- The lab reaches the proxy through `kubectl port-forward` with platform
  credentials, standing in for an ingress. A real cluster exposes it
  through the platform Gateway (ADR 0015).

## Consequences

- `make tenant-metrics-up` installs it after `make monitoring-up`;
  `make test-tenant-metrics` runs in the cost CI shard. It checks, for both
  tenants and both identities:
  - the Pod's hardening, and that prom-label-proxy holds no token;
  - that a tenant reads its own namespace's series and cost, and is refused
    the other tenant's, `monitoring`, an empty namespace, several
    namespaces at once, a query naming another namespace, POST, unserved
    endpoints, no token and another component's token;
  - that the assistant's right-sizing reports a Prometheus history;
  - that tenant Pods reach the proxy but not Prometheus, and a namespace
    that is not a tenant's cannot reach the proxy.
- `go test ./internal/cli` checks that `aegisctl mcp` sends the token over
  HTTPS only, verifies the server's name and never sends a write.
- Onboarding a tenant adds the `namespaces/metrics` rule to its Roles and
  the egress rule to its network policy, as the two samples have.
