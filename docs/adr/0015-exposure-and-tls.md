# ADR 0015: Exposure through Gateway API, with TLS

Status: accepted.

## Context

Applications were reachable only inside the cluster, through their ClusterIP
Service. ADR 0003's target API has an `exposure` field. The roadmap's
Network/TLS row asks for ingress or Gateway, DNS, TLS and a connectivity
runbook. ADR 0013 left canaries replica-weighted: a 10% step meant one Pod in
ten, not one request in ten.

Gateway API is the Kubernetes networking SIG's successor to Ingress. It
splits the platform's part (GatewayClass and Gateway, with listeners and
certificates) from the application's part (HTTPRoute). Argo Rollouts has a
Gateway API traffic router plugin that sets HTTPRoute backend weights.

## Decision

1. **API: `spec.exposure.enabled`.** An exposed application is published at
   `https://<name>.<namespace>.<domain>/`, and `status.url` reports it. The
   hostname is derived, not chosen: a tenant can't claim another tenant's
   name, and the per-tenant wildcard certificate covers it. ADR 0003's
   free-form `hostname` is left out until there is a way to check
   ownership of a name (DNS delegation per tenant, or an allow-list).
2. **Aegis renders a Gateway API `HTTPRoute`** (standard channel,
   `gateway.networking.k8s.io/v1`) as a controlled child: owner reference,
   deletion through the finalizer, removal when exposure is turned off. Aegis
   uses the typed `sigs.k8s.io/gateway-api` module, not unstructured objects
   as for Rollouts (ADR 0013). Gateway API is a Kubernetes SIG project with
   versioned Go types, and the HTTPRoute is a core part of the contract. Every
   field the API server would default is set explicitly, so a rerun writes
   nothing.
3. **One platform Gateway, one HTTPS listener per tenant.** The Gateway
   `aegis-gateway/aegis` has a listener named after each tenant namespace,
   for `*.<tenant>.<domain>`, that admits HTTPRoutes from that namespace
   only. Aegis attaches each route to its own tenant's listener by
   `sectionName`. A route in one tenant that claims another tenant's hostname
   on either listener is not accepted. The controller learns the Gateway and
   domain from flags (`--gateway`, `--exposure-domain`), set in the
   environment's overlay.
4. **Readiness includes the route.** An exposed application is Ready only
   when the workload is ready and the Gateway reports the route `Accepted`
   for its current generation. A rejected route, or one whose backends don't
   resolve, makes the application `ReconcileFailed` with the Gateway's reason.
5. **Envoy Gateway v1.10.0 in the Kind lab**, a conformant Gateway API
   implementation from the Envoy project, installed from its release
   `install.yaml`, pinned by SHA-256. Kind has no load balancer, so an
   `EnvoyProxy` resource makes the proxy Service ClusterIP. Tests reach it
   from inside the cluster.
6. **TLS from cert-manager v1.21.3.** In the lab, a self-signed ClusterIssuer
   signs a CA, a CA ClusterIssuer issues the Gateway's certificate for every
   tenant wildcard, and the listeners terminate TLS with it. Only the Gateway
   namespace holds the private key. Tenants can't read it.
7. **Request-weighted canaries when exposed.** For an exposed canary, Aegis
   creates `<name>-stable` and `<name>-canary` Services and a route with
   both as backends (100 and 0 to start). It configures the Rollout's
   `argoproj-labs/gatewayAPI` plugin (v0.18.0), which then sets the weights
   at each step. While a canary runs, the plugin owns the weights and Aegis
   keeps them, as Aegis keeps the HPA's replica count (ADR 0014). Argo
   Rollouts also adds a pod-template hash to each Service's selector, and
   Aegis keeps that too. The Rollouts controller downloads the plugin binary
   at start-up. `make gateway-up` pins it by SHA-256 per architecture and
   grants the Rollouts service account access to HTTPRoutes.
8. **Tenants read their routes and can't write them.** Developers can read
   HTTPRoutes in their namespace. They can't create or change HTTPRoutes,
   Gateways or ReferenceGrants, or read the Gateway namespace's secrets. The
   tenant NetworkPolicy admits the platform Gateway's proxy Pods (selected
   by namespace and Envoy Gateway's owning-gateway labels) to the
   application port only.
9. **Optional dependency, detected at start-up.** As with Argo Rollouts,
   the controller checks once whether the cluster serves HTTPRoute. Without
   it, or without the flags, an exposed application is `ReconcileFailed` with
   a message saying what is missing. After installing Gateway API, restart
   the controller.

## Accepted deviations

- **A self-signed lab CA and an `.internal` domain.** The lab has no public
  DNS name, so it can't get a publicly trusted certificate. Clients trust the
  lab CA explicitly. `.internal` is reserved for private use, so it can't
  collide with a real name. On EKS, the same Gateway would use an ACME (for
  example Let's Encrypt with DNS-01) or AWS Private CA issuer and a real
  zone. Nothing in the controller depends on which issuer is used.
- **A ClusterIP proxy Service in Kind.** The standard proxy Service is a
  LoadBalancer. Kind has no load-balancer controller, so the Gateway would
  never be `Programmed`. The EKS overlay should use the default, behind the
  AWS Load Balancer Controller.
- **Envoy Gateway's bundled CRDs.** Its `install.yaml` installs Gateway API's
  experimental-channel CRDs. Aegis uses only standard-channel fields, and
  envtest loads the standard-channel HTTPRoute CRD, so Aegis doesn't depend
  on experimental fields.

## Accepted limitations

- **Onboarding a tenant adds a listener** to the shared Gateway. Gateway
  API's ListenerSet would let each tenant own its listeners. Check its
  channel and Envoy Gateway's support before adopting it.
- **No DNS automation.** In the lab, clients resolve hostnames through
  `hostAliases`. On EKS, ExternalDNS or a wildcard record per tenant would
  point the domain at the load balancer.
- **Only exposed canaries are request-weighted.** In-cluster callers that use
  the application's Service still get replica-weighted traffic.
- **HTTP only, one path prefix.** There are no path rules, header matches,
  redirects, gRPC or TCP routes, and no per-application certificates.

## Consequences

- CI runs `make gateway-up` and `make test-gateway` after the scaling stage.
- The isolation suite checks HTTPRoute read access and denied writes in both
  tenants, and denied access to the Gateway's namespace.
- The gateway suite checks HTTPS with the lab CA, rejection of an untrusted
  client, rejection of hostname theft between tenants, the NetworkPolicy
  boundary from the Gateway's namespace, and a request-weighted canary under
  load.
