# Cost per tenant and per application

Aegis prices what each tenant and each application holds with
[OpenCost](https://www.opencost.io/). OpenCost takes each container's
allocated CPU and memory, which is the larger of its request and its use,
and prices it at its node's hourly price. Aegis already knows who owns each
Pod:
- the namespace is the tenant;
- the `platform.aegishq.dev/application` label names the application;
- the `platform.aegishq.dev/database` label names the application a
  database's Pods belong to ([databases](databases.md)), so an
  application's cost includes its database.

So cost needs no configuration per application
([ADR 0018](adr/0018-cost-attribution.md)).

Cost data is for the platform team. OpenCost cannot limit its API to one
namespace, so tenants have no access to it.

## In the Kind lab

```sh
make local-up monitoring-up cost-up
make test-cost
```

The lab prices CPU at $0.031611 per vCPU-hour and memory at $0.004237 per
GiB-hour. These are OpenCost's documented default prices, not a cloud's.
To change them, edit `opencost.customPricing.costModel` in
[deploy/opencost/values.yaml](../deploy/opencost/values.yaml) and run
`make cost-up` again.

Data starts when OpenCost starts. The first numbers appear after a few
minutes.

## Reading cost

**Grafana.** Open the "Aegis cost" dashboard, which shows monthly cost at
730 hours a month:
- for the cluster, as allocated to Pods and as idle;
- per tenant;
- per application.

```sh
kubectl --context kind-aegis -n monitoring port-forward service/kube-prometheus-stack-grafana 3000:80
```

**Prometheus.** The recording rules, in US dollars per hour:

| Series | Labels |
| --- | --- |
| `namespace:aegis_cost_dollars_per_hour:sum` | `namespace` |
| `namespace_application:aegis_cost_dollars_per_hour:sum` | `namespace`, `application` |
| `pod:aegis_cost_dollars_per_hour:sum` | `namespace`, `pod` |
| `cluster:aegis_node_cost_dollars_per_hour:sum` | none |
| `cluster:aegis_idle_cost_dollars_per_hour:sum` | none |

**The OpenCost API**, over a port-forward. That needs `pods/portforward` in
the `opencost` namespace, which only cluster administrators have:

```sh
kubectl --context kind-aegis -n opencost port-forward service/opencost 9003
curl -sG localhost:9003/allocation -d window=24h -d accumulate=true \
  -d aggregate=namespace,label:platform.aegishq.dev/application
```

Each result lists the application's average CPU and memory requests and
use, its CPU and memory cost and its total cost over the window.

## Savings from right-sizing

Give `aegisctl mcp` the same two prices, and its `recommend_rightsizing`
tool reports what the reserved requests cost a month before and after the
change, and the saving:

```sh
aegisctl mcp --namespace team-payments --repo ~/src/platform-config \
  --cpu-price 0.031611 --memory-price 0.004237
```

```json
"cost": {"currency": "USD", "monthlyBefore": 286.19, "monthlyAfter": 40.56, "monthlySaving": 245.63,
         "basis": "requests priced at 0.031611 per vCPU-hour and 0.004237 per GiB-hour, 730 hours a month"}
```

The prices are flags because the assistant's identity cannot read OpenCost
(ADR 0017). Keep them equal to OpenCost's prices.

## For tenants

Tenants read their own namespace's cost series through the tenant-scoped
Prometheus API: see [your namespace's metrics](tenant-metrics.md). There
is no tenant dashboard yet.

## What it does not show

- **A bill.** These are list prices for requests and use. Storage, network
  egress, load balancers and the EKS control plane are not included.
- **AWS prices in the lab.** On EKS, OpenCost reads AWS's public on-demand
  prices from each node's provider ID, which needs no IAM. Spot prices and
  billed costs need IAM, and are not set up yet.
