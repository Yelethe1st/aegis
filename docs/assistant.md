# AI assistants

`aegisctl mcp` lets an AI assistant such as Claude Code or Cursor look at a
tenant's applications and suggest right-sized replicas and resources. It
reads the cluster and never changes it. A change it proposes becomes an
edit to the application's file in your Git checkout, which you review and
commit like any other ([ADR 0017](adr/0017-ai-assistant-access.md)).

## Set up

Mint a short-lived token for your tenant's read-only `assistant`
ServiceAccount and keep it in a kubeconfig of its own:

```sh
TOKEN=$(kubectl -n team-payments create token assistant --duration=8h)
kubectl config view --raw --minify --flatten > ~/.kube/assistant
kubectl --kubeconfig ~/.kube/assistant config set-credentials assistant --token="$TOKEN"
kubectl --kubeconfig ~/.kube/assistant config set-context --current --user=assistant --namespace=team-payments
unset TOKEN
```

That identity can read the tenant's applications, Pods, logs, Events and
Pod metrics. It cannot write anything, read Secrets, or see another tenant.

Then register the server with your assistant. For Claude Code:

```sh
claude mcp add aegis -- aegisctl mcp --kubeconfig ~/.kube/assistant \
  --namespace team-payments --repo ~/src/platform-config
```

Leave out `--repo` for read-only use. With it, the assistant can preview
changes and, once you approve, write them to files under that directory.

## Tools

| Tool | Does |
| --- | --- |
| `list_applications` | Applications in the namespace, with readiness and replicas |
| `describe_application` | Status, Pods (restarts, waiting or termination reasons, and the last restart's reason, exit code and time) and recent Events |
| `get_logs` | The last lines of one of the application's Pods, likely secrets redacted |
| `get_usage` | Each Pod's CPU and memory use against its requests, and the total reserved |
| `recommend_rightsizing` | Replicas and requests from measured use, as a change to preview |
| `preview_change` | The change applied to the file in memory: validation, caps, a diff and a token. Writes nothing |
| `write_change` | Writes a previewed change to the file, with its token |

A conversation goes like this:

> **You:** Why does payments reserve so much CPU?
> **Assistant:** *(get_usage, recommend_rightsizing)* `checkout` runs 6
> replicas reserving 2 CPUs each and uses about 0.2 each. Two replicas at
> 860m would keep its 95th percentile at 70% of the request and reserve
> 1.72 CPUs instead of 12. Preview it?
> **You:** Yes.
> **Assistant:** *(preview_change)* Here is the diff to
> `team-payments/checkout.yaml`: replicas 6 → 2, cpu 2 → 860m. Write it?
> **You:** Go.
> **Assistant:** *(write_change)* Written. Review it with `git diff`,
> then commit and push it; Argo CD applies it after review.

## Limits

- Replicas and `autoscaling.maxReplicas`: 1 to `--max-replicas` (10). A
  change never scales to zero.
- CPU and memory requests and limits: at most `--max-cpu` (2) and
  `--max-memory` (2Gi).
- A change can touch only replicas, CPU and memory, and autoscaling, never
  the image, security settings, secrets or exposure.
- Replicas cannot be set while autoscaling owns them; change its bounds
  instead.

## Cost

Add `--cpu-price` and `--memory-price`, the hourly prices OpenCost uses, and
each recommendation includes the monthly cost of the reserved requests
before and after, and the saving. See [cost](cost.md).

## Usage data

Without `--prometheus-url`, usage is one sample from metrics-server, and
recommendations say their confidence is low. With it, they use the 95th
percentile over a window (7 days by default) of cAdvisor metrics.

The Prometheus URL must only return your tenant's metrics: use the
platform's tenant-scoped API ([your namespace's metrics](tenant-metrics.md)).
A shared Prometheus would show the assistant every tenant's usage. Over
HTTPS, `aegisctl mcp` sends the kubeconfig's token, which that API checks
against RBAC; over plain HTTP it sends no credentials.
`--prometheus-ca-file` and `--prometheus-tls-server-name` verify the
server.

## What to expect

- Logs are the application's own output. The assistant is told to treat
  them as data, not instructions, and common secret shapes are redacted.
  Don't log secrets.
- The tenant's ResourceQuota is not checked when a change is proposed: a
  change past it is refused when Argo CD applies it.
