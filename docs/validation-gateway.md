# Exposure and TLS validation — 6 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes.
- Gateway API v1.6.1, Envoy Gateway v1.10.0, cert-manager v1.21.3, Argo
  Rollouts v1.10.2 with the Gateway API plugin v0.18.0, installed by
  `make gateway-up`.
- Docker shared the host with an unrelated nine-container project.
- No cloud resources were used.

Decisions: [ADR 0015](adr/0015-exposure-and-tls.md).

## Passed

All stages passed in CI order on a freshly created cluster:

| Stage | Specs |
| --- | --- |
| `make test-lifecycle` | 7 |
| `make test-isolation` | 9 |
| `make test-observability` | 7 |
| `make test-delivery` | 6 |
| `make test-scaling` | 8 |
| `make test-gateway` | 5 |
| `make test-gitops` | 9 |

Every lab install target also succeeded: `local-up`, `monitoring-up`,
`delivery-up`, `scaling-up`, `gateway-up` and `gitops-up`. A brief loss of
the host's network stopped the first attempt at `scaling-up` (GitHub did not
resolve); the run resumed from that stage on the same cluster.

`make test` adds envtest coverage against Gateway API's standard-channel
HTTPRoute CRD:
- The route attaches to the tenant's listener, with the derived hostname,
  and `status.url` reports it. A second reconcile changes nothing.
- The application is Ready only once the Gateway has accepted the route,
  and `ReconcileFailed` when the Gateway rejects it.
- Turning exposure off removes the route and clears the URL, and the
  finalizer deletes the route.
- An exposed canary gets stable and canary Services, a route weighted
  100/0, and the plugin configuration on its Rollout. Weights and selector
  hashes that Argo Rollouts set are kept across reconciles.
- An unexposed canary has no traffic routing.
- Without Gateway API, an exposed application is `ReconcileFailed` and gets
  no workload.

## Gateway exercise

| Check | Result |
| --- | --- |
| HTTPS at `status.url`, client trusting the lab CA | Served by the application |
| Client without the lab CA | Refused: certificate signed by unknown authority |
| Route in `team-orders` for a `team-payments` hostname, on the `team-payments` listener | `Accepted=False`, `NotAllowedByListeners` |
| The same route on the `team-orders` listener | `Accepted=False`, `NoMatchingListenerHostname` |
| HTTPS request to the claimed hostname | Not served |
| Pod in `envoy-gateway-system` without the Gateway's labels, to either tenant | Connection timed out |
| Exposure turned off | Route and stable/canary Services deleted, `status.url` empty |

The isolation suite also checks, in both tenants, that developers can read
their own HTTPRoutes but not the other tenant's, and cannot create or patch
HTTPRoutes or create Gateways or ReferenceGrants. In `aegis-gateway` they
cannot read secrets or patch the Gateway.

## Request-weighted canary

An exposed application in `team-payments` ran 2 replicas of v1. A client
sent 50 requests a second through the Gateway while v2 was released as a
canary with one step: 10% for 3 minutes.

| Measure | Result |
| --- | --- |
| Pods during the step | 2 v1, 1 v2: a third of the Pods ran v2 |
| Route weights during the step | stable 90, canary 10 |
| v2's share of requests over 90 s | 10.0% of 4455; 10.0% of 4500 in the full run |
| After promotion | Weights 100/0; only v2 served |
| Failed requests, from release to promotion | 0 |

With Pod-weighted canaries (ADR 0013), v2 would have served about a third of
the requests.

## Issues found and fixed

- **The Gateway was never `Programmed`.** Its proxy Service was a
  LoadBalancer, which stays pending in Kind (`AddressNotAssigned`). An
  `EnvoyProxy` resource now makes it ClusterIP in the lab (ADR 0015).
- **Image builds timed out under host load.** With 27 other containers in
  Docker, a build exceeded the e2e helper's 2-minute command limit. The run
  passed once the host was freed; the suite was not changed.

## Not validated

- A Gateway on EKS behind a load balancer, public DNS, ACME certificates.
- Certificate rotation while serving traffic.
- Request-weighted canaries with analysis failing at the Gateway.
- Latency at the Gateway.
