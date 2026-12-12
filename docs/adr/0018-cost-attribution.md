# ADR 0018: Cost attribution with OpenCost

Status: accepted.

## Context

A platform team needs to know what each tenant and each application costs,
and a developer right-sizing an application needs to know what a change
saves. Aegis already knows who owns what:
- the namespace is the tenant;
- the controller labels every Pod it runs with
  `platform.aegishq.dev/application`.

What is missing is a price for the CPU and memory those Pods hold.

OpenCost is the CNCF project for this. It prices each container's allocated
CPU and memory, which is the larger of its request and its use, at its
node's hourly price. It reads usage from Prometheus and reports cost:
- through an allocation API, aggregated by namespace, label or controller;
- as Prometheus metrics.

ADR 0003 makes Aegis lead OpenCost for both projects; Atlas reuses the
install and adds GPU cost.

## Decision

1. **OpenCost from its Helm chart, pinned and checksummed.** The lab
   installs chart 2.5.34 (OpenCost 1.121.4, images pinned by digest) with
   `make cost-up`. The chart's digest is checked against the chart
   repository's index (`deploy/opencost/release.env`), as for
   kube-prometheus-stack (ADR 0012).
2. **It reads the lab Prometheus.** No second Prometheus is installed.
   - The lab Prometheus now scrapes the kubelet's cAdvisor endpoint. It keeps
     only the series OpenCost queries, and only those that belong to a Pod.
   - OpenCost emits the Kubernetes object metrics it needs itself: requests,
     Pod labels and node capacity. So the lab runs no kube-state-metrics or
     node-exporter.
   - Prometheus scrapes OpenCost's metrics through a ServiceMonitor.
3. **Only the API runs.** The UI and OpenCost's MCP server are disabled:
   - neither has authentication;
   - the API has no per-namespace authorization.

   Anyone who reached them would see every tenant's cost. Platform-wide cost
   is for the platform team.
4. **Restricted Pod Security.** The chart's default security context is
   empty, so the values set what the "restricted" profile needs:
   - non-root, as the image's user 1001;
   - a read-only root filesystem;
   - no capabilities and no privilege escalation;
   - the RuntimeDefault seccomp profile.

   The `opencost` namespace enforces the profile.
5. **Only Prometheus reaches it.** An ingress NetworkPolicy admits the
   platform Prometheus on port 9003 and nothing else. The platform team uses
   `kubectl port-forward`, which needs `pods/portforward` in `opencost`.
   Tenants have no RBAC in `opencost`, and their own egress policy already
   stops their Pods.
6. **Cost per tenant and per application are recording rules**
   (`config/cost`), unit-tested with promtool:

   | Rule | Meaning |
   | --- | --- |
   | `pod:aegis_cost_dollars_per_hour:sum` | Each Pod's allocated CPU and memory at its node's prices |
   | `namespace:aegis_cost_dollars_per_hour:sum` | Per tenant |
   | `namespace_application:aegis_cost_dollars_per_hour:sum` | Per application, by the application label, plus its database's Pods by the `platform.aegishq.dev/database` label (ADR 0021) |
   | `cluster:aegis_node_cost_dollars_per_hour:sum` | The nodes' whole price |
   | `cluster:aegis_idle_cost_dollars_per_hour:sum` | What no Pod is allocated |

   A Grafana dashboard ("Aegis cost") shows them monthly, at 730 hours a
   month, as OpenCost does.
7. **Savings in `aegisctl mcp`.** With `--cpu-price` and `--memory-price`,
   `recommend_rightsizing` prices the reserved requests before and after the
   proposed change. It uses the same two hourly prices as OpenCost, and
   reports the monthly cost and saving. It needs no cost data from the
   cluster, so the assistant's tenant-scoped identity (ADR 0017) is
   unchanged.

## Deviations

- **Lab prices, not a cloud's.** Kind has no cloud provider, so the lab uses
  OpenCost's documented default custom prices: $0.031611 per vCPU-hour and
  $0.004237 per GiB-hour (OpenCost `configs/default.json`, based on GCP
  us-central1). The chart's own defaults (CPU 1.25, RAM 0.50) are
  placeholders. On EKS, OpenCost reads AWS's public on-demand list prices
  from the node's provider ID, which needs no IAM. Spot prices and billed
  costs (CUR) need IAM and are not part of this stage.
- **No tenant-facing cost view.** OpenCost cannot scope its API to a
  namespace. Since ADR 0020, tenants read their own cost series through the
  tenant-scoped Prometheus API; there is still no tenant dashboard.
- **The kubelet scrape skips TLS verification.** This is the
  kube-prometheus-stack chart's default for the kubelet ServiceMonitor,
  because kubelets serve self-signed certificates in Kind (ADR 0014).
- **The kube-prometheus-stack ServiceMonitor selector admits the chart's
  own label.** The chart labels its kubelet ServiceMonitor
  `part-of: kube-prometheus-stack` and ignores an added `part-of` label. The
  selector admits that value; the kubelet monitor is the only chart monitor
  switched on.
- **Digest-pinned images are pulled on each Kind node.** `docker save`
  drops the name of a `repo:tag@sha256:` reference, so Kind imported the
  OpenCost image unnamed and the kubelet could not find it.
  `scripts/kind-preload.sh` now pulls those references on each node, by
  digest.

## Accepted limitations

- Cost is an estimate from requests, use and list prices, not a bill. It
  leaves out storage the lab does not use, network egress, load balancers
  and the EKS control plane.
- Data starts when OpenCost and the cAdvisor scrape start. The lab
  Prometheus keeps one day (ADR 0012), so the lab shows a day at most.
- `aegisctl mcp`'s prices are flags. They must be kept equal to OpenCost's
  by hand; the cost guide says where both are set.

## Consequences

- `make test-alerts` unit-tests the cost rules with promtool: per Pod, per
  tenant, per application (the same name in two tenants), a Pod outside any
  application, and idle cost.
- `make test` covers the cost estimate and the price flags.
- `make test-cost` runs in Kind, as its own CI shard. It checks:
  - OpenCost's hardening: the restricted profile, one container and only
    its API port;
  - cost per tenant and per application against the application's requests
    at the lab prices, within 1%;
  - the allocation API's split by tenant and application;
  - in both tenants, that developers cannot reach OpenCost through the API
    server or a port-forward;
  - that neither a tenant Pod nor a Pod in a namespace without network
    policy can connect to it.
