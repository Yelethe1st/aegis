# Exposing an application

By default an application is reachable only inside the cluster, through its
Service. With `spec.exposure.enabled`, Aegis publishes it over HTTPS through
the platform Gateway ([ADR 0015](adr/0015-exposure-and-tls.md)). The cluster
must run a Gateway API implementation and the platform Gateway; in the Kind
lab that is `make gateway-up`.

```yaml
apiVersion: platform.aegishq.dev/v1alpha1
kind: PlatformApplication
metadata:
  name: hello
  namespace: team-payments
spec:
  image: ghcr.io/yelethe1st/hello@sha256:...
  exposure:
    enabled: true
```

- The application is published at `https://<name>.<namespace>.<domain>/`.
  In the Kind lab the domain is `apps.aegis.internal`, so this example is
  `https://hello.team-payments.apps.aegis.internal/`.
- `status.url` reports the address once exposure is set up:

  ```sh
  kubectl -n team-payments get papp hello -o wide
  ```

- The application is `Ready` only once the Gateway has accepted its route.
  If the Gateway rejects it, the application is `ReconcileFailed` and the
  message gives the Gateway's reason.
- Every path is sent to the application's port. TLS ends at the Gateway: the
  application serves plain HTTP.
- To stop publishing, remove `exposure` or set `enabled: false`. Aegis
  deletes the route and clears `status.url`.

## Canaries

An exposed canary is weighted by request, not by Pod. A step with weight 10
sends about 10% of the Gateway's requests to the new version, whatever the
replica count. Aegis creates `<name>-stable` and `<name>-canary` Services,
and Argo Rollouts sets the route's weights at each step. See
[canary delivery](progressive-delivery.md).

## In the Kind lab

The lab Gateway's certificate is signed by a lab CA, so clients must trust
it. It is in the `ca.crt` key of the `aegis-lab-ca` secret in the
`cert-manager` namespace. Kind has no load balancer, so the Gateway is only
reachable from inside the cluster, and nothing resolves the hostnames. A
client Pod needs a `hostAliases` entry that maps the hostname to the Gateway
proxy's ClusterIP:

```sh
kubectl -n envoy-gateway-system get svc \
  -l gateway.envoyproxy.io/owning-gateway-namespace=aegis-gateway,gateway.envoyproxy.io/owning-gateway-name=aegis
```

## What tenants can do

Developers can read the HTTPRoute in their namespace:

```sh
kubectl -n team-payments get httproute hello -o yaml
```

They can't write routes, Gateways or ReferenceGrants, and they can't read
the Gateway's certificate. Each tenant's listener accepts routes from that
tenant's namespace only, for its own hostnames. The tenant network policy
admits the platform Gateway's proxy to the application port, and nothing
else from outside the namespace.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| `Exposure needs Gateway API ...` | The cluster has no HTTPRoute CRD, or the controller lacks `--exposure-domain` and `--gateway`. After installing Gateway API, restart the controller. |
| `Waiting for the Gateway to accept the route` | `kubectl -n aegis-gateway get gateway aegis`: the Gateway must be `Programmed`. Check the Envoy Gateway logs in `envoy-gateway-system`. |
| `The Gateway did not accept the route: NotAllowedByListeners` | The Gateway has no listener for this tenant. A platform administrator adds one when onboarding the tenant. |
| TLS error on the client | The client doesn't trust the CA that issued the Gateway's certificate, or the certificate isn't `Ready`: `kubectl -n aegis-gateway get certificate`. |
| `503` from the Gateway | The application has no ready Pods, or the tenant network policy doesn't admit the Gateway proxy. |
