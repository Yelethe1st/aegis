# ADR 0017: AI assistant access through MCP

Status: accepted.

## Context

Developers use AI assistants (Claude Code, Cursor) that can call tools over
the Model Context Protocol (MCP). An assistant that could see an
application's Pods, logs and resource use could explain failures and find
waste. The common way to give it that is a server that reads the cluster
and changes it directly, behind a preview and a confirmation.

That does not fit Aegis:
- A direct patch to a Deployment is undone by the reconciler within 30
  seconds, because replicas and resources come from the `PlatformApplication`.
- A direct edit of the `PlatformApplication` is undone by Argo CD's
  self-heal.
- `aegisctl` must never write to the cluster. Git and Argo CD are the only
  writers (ADR 0002, ADR 0010).

## Decision

1. **`aegisctl mcp`**, a stdio MCP server built on the official Go SDK,
   inside the CLI. It reuses the CLI's read-only client (a transport that
   refuses any non-GET request), its status and diagnostics, and its
   two-layer validation. The unit test that rejects client write verbs in
   `internal/cli` covers it.
2. **Read tools, which never change anything:**
   - `list_applications` and `describe_application`: readiness,
     Pods, restarts and recent Events.
   - `get_logs`: the last lines (100 by default, at most 500 and 64 KiB) of
     one of the application's own Pods.
   - `get_usage`: each Pod's CPU and memory use against the declared
     requests, and the total reserved.
   - `recommend_rightsizing`: replicas and requests from measured use.
3. **Changes are edits to the declaration in a Git checkout, never to the
   cluster.** With `--repo`, two more tools:
   - `preview_change` finds the one file under the checkout that declares
     the application, applies the change in memory, keeping comments and
     other documents, runs the same two layers as `aegisctl validate`, and
     returns a unified diff and a token. It writes nothing.
   - `write_change` writes the file only with that token, which is a hash
     of the change and the file's content at preview. A different change,
     or a file changed since, needs a new preview.

   The developer then reviews the file, commits it and pushes it through
   the usual review, and Argo CD applies it (ADR 0010). Git history is the
   audit log.
4. **A change can touch only** `replicas`, the CPU and memory requests and
   limits, and `autoscaling`. The change type has no other fields, so the
   image, security settings, secrets and exposure are out of reach.
   Replicas cannot be set while autoscaling owns them (ADR 0014).
5. **Hard caps in the server**, on top of the API's own validation:
   - replicas and `maxReplicas` between 1 and `--max-replicas` (10 by
     default), so a change never scales to zero;
   - CPU and memory at most `--max-cpu` (2) and `--max-memory` (2Gi).
6. **Scope, in two layers:**
   - The server serves only the namespaces given with `--namespace`.
   - It is meant to run as the tenant's `assistant` ServiceAccount. Its
     Role reads `PlatformApplication`s, Pods, Pod logs, Events and Pod
     metrics in its own namespace, and nothing else: no writes, no
     Secrets, no exec or port-forward. Developers can mint short-lived
     tokens for it (`kubectl create token assistant`), and for no other
     ServiceAccount.

   Even a server that skipped its own checks could not read another tenant
   or write anything.
7. **Logs are untrusted input.** They go into the model's context, so they
   could carry instructions (prompt injection) or credentials. The tool
   says so in its result and its description, and replaces likely secrets:
   - private keys, credentials in URLs, bearer tokens and JWTs;
   - AWS, GitHub and Slack token shapes;
   - `key=value` pairs whose key names a secret.

   The server's instructions tell the assistant to show every diff and wait
   for the user's approval before `write_change`. Even if the model is
   manipulated, the worst it can do is propose a file change that a person
   reviews.
8. **Right-sizing rules**, kept simple and explained in each result:
   - **Fixed replicas:** the count is the fewest that keep the 95th
     percentile of total CPU at 70% of the current request per Pod. It never
     drops below two for an application that has two or more, or below one,
     and never exceeds the cap. The CPU request is then sized for 70% at
     that count.
   - **Autoscaled:** replicas stay with the autoscaler. The CPU request is
     sized so that the current load sits at its CPU target.
   - **Memory:** the request is the highest per-Pod 95th percentile plus
     30%.
   - **Rounding and limits:** CPU rounds up to 10m and memory to 16Mi.
     Limits only rise, to stay at or above the new requests.
9. **Usage sources:**
   - By default, metrics-server: one sample, reported as low confidence.
   - With `--prometheus-url`, the 95th percentile over a window (7 days by
     default) from cAdvisor metrics, queried with GET only.

## Deviations

- **No Kyverno cap on replicas or resources.** An admission policy cannot
  tell an assistant's commit from a person's, because Argo CD applies
  both. A cluster-wide cap at the server's limits would also bind every
  application. The cluster-side bounds stay what they were: the CRD's
  validation, the tenant's ResourceQuota and LimitRange. Review is the gate
  for an assistant's proposal, as for anyone's.
- **Prometheus history needs a tenant-scoped endpoint.** A shared
  Prometheus holds every tenant's metrics, and handing it to one tenant's
  assistant would leak the others'. The standard answer is a label-enforcing
  proxy such as prom-label-proxy in front of it, which the lab does not run.
  The Prometheus source is therefore unit-tested against a fake server, and
  the Kind e2e uses metrics-server. The lab Prometheus scrapes cAdvisor
  since ADR 0018, but is not tenant-scoped.
- **SDK v1.8.0, not v1.9.0.** v1.9.0 was released on 2026-11-30, less than
  the project's two weeks before it was adopted. Dependabot proposes it once
  its cooldown passes.

## Accepted limitations

- The tenant's ResourceQuota is not checked when a change is proposed. A
  change past it is refused when Argo CD applies it, and the result says so.
- Redaction is a best effort for common shapes. An application should not
  log secrets.
- `write_change` edits one file in a local checkout. It does not commit,
  push or open a pull request: those stay with the developer.
- The tool annotations (read-only, non-destructive) are hints that clients
  may show. The guarantees come from the read-only transport, the change
  type, the caps and RBAC.

## Consequences

- `make test` covers:
  - every tool over the SDK's in-memory transport;
  - namespace refusal, caps and the API's rules;
  - edits that keep comments, and the token binding;
  - the right-sizing maths, the Prometheus queries and redaction.
- The isolation suite checks the assistant identity in both tenants:
  - reads allowed in its own tenant and denied in the other;
  - writes, Secrets, exec and port-forward denied;
  - developers can mint its tokens in their own tenant only, and no other
    ServiceAccount's.
- `make test-assistant` drives `bin/aegisctl mcp` with a developer-minted
  assistant token in Kind. It checks:
  - reads, logs and usage;
  - refusal of the other tenant by the server and again by the API server
    when the server is told to allow it;
  - caps;
  - a previewed and written change that leaves the cluster's application
    unchanged.
