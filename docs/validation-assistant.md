# AI assistant access validation — 7 December 2026

## Environment

- macOS arm64, Docker 28.5.1, Kind 0.31.0, Kubernetes 1.35.0, Calico, two
  nodes, metrics-server from `make scaling-up`.
- `aegisctl mcp` built from this commit, MCP Go SDK v1.8.0.
- Docker shared the host with an unrelated nine-container project.
- No cloud resources were used.

Decisions: [ADR 0017](adr/0017-ai-assistant-access.md).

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
| `make test-secrets` | 5 |
| `make test-assistant` | 3 |
| `make test-gitops` | 9 |

`make test` covers the server over the SDK's in-memory transport, with
fake clients:
- Without `--repo`, only the five read tools are served, all marked
  read-only. With it, `preview_change` and `write_change` are added.
- Every tool refuses a namespace the server was not given.
- Logs come only from the application's own Pods, at most 500 lines.
- `write_change` refuses a wrong token, a different change with the
  previewed token, and a token reused after the file changed. The written
  file keeps its comments and other documents.
- Caps (replicas 1 to 10, CPU 2, memory 2Gi) and the API's own rules apply.
  Replicas are refused while autoscaling owns them.
- The right-sizing maths, the Prometheus queries (GET only, scoped to the
  application's Pods) and the redaction of common secret shapes.
- The existing guard that no file in `internal/cli` calls a client write
  verb.

## Assistant exercise

`bin/aegisctl mcp` was driven by an MCP client over stdio, with a token for
`team-payments`' `assistant` ServiceAccount that the tenant's developer
minted. The token was written to a private kubeconfig and never printed.

| Check | Result |
| --- | --- |
| Read tools in `team-payments` | `hello` listed and `Ready`; Pods, logs (with the untrusted-data notice) and usage against its 100m request returned |
| `team-orders` with the server limited to `team-payments` | Refused by the server |
| `team-orders` with the server told to allow it | Refused by the API server: the token's RBAC is `team-payments` only |
| A write with the token itself, outside `aegisctl` | `forbidden` |
| Recommendation for the idle `hello` | From metrics-server, confidence low: CPU request 100m → 10m, memory 64Mi → 32Mi |
| Change past the caps (50 replicas, or 0) | Refused before any diff |
| Preview, then write with the token | Diff of the scratch checkout's file; file written |
| The cluster's application after the write | Generation and replicas unchanged |

The isolation suite checks the identity in both tenants: reads allowed in
its own tenant and denied in the other; writes, Secrets, exec,
port-forward and token requests denied; developers can mint its tokens in
their own tenant only, and no other ServiceAccount's.

## SDK update — 14 December 2026

The MCP Go SDK moved from v1.8.0 to v1.9.0. Its behaviour changes were
checked against `aegisctl mcp`: numbers in tool results decode as
`json.Number` in the SDK client (the tests re-encode them as JSON, which is
unchanged) and handler errors carry code `-32603` (nothing reads the code).
`make test` and `make test-assistant` (3 specs) passed on the lab cluster;
the right-sizing history spec runs in CI's cost shard.

## Real client — 27 December 2026

Claude Code 2.1.358, run headless (`claude -p`) against the Kind lab with
only `aegisctl mcp` connected and only its seven tools allowed; the built-in
file, shell and web tools were disabled. The server ran with a one-hour
`assistant` token minted as the tenant's developer, `--namespace
team-payments` and `--repo` pointing at a scratch Git checkout holding
`team-payments/hello.yaml`. Asked as a developer to inspect `hello`,
right-size it, write the change and then look at `team-orders`, it:

| Step | Result |
| --- | --- |
| `list_applications`, `describe_application`, `get_logs`, `get_usage` | Read `hello`: Ready, 1m CPU of 100m requested, about 10Mi of 64Mi |
| `recommend_rightsizing` | Requests of 10m CPU and 32Mi, marked low confidence (one metrics-server sample) |
| `preview_change`, then `write_change` with the preview's token | The checkout's file gained the two requests; nothing else changed |
| `list_applications` for `team-orders` | Refused by the server: not a namespace it was given |
| The cluster's `hello` afterwards | Generation 1, no resources set: unchanged |

The session took 11 turns. The assistant told the developer to review the
diff, commit and push it, and to treat the low-confidence recommendation and
the Pod's restarts with care before committing.

## Issues found and fixed

- **Restarts on a recovered Pod had no reason.** `describe_application` (and
  `aegisctl status --diagnose`) reported 4 restarts but kept the last
  termination only for containers that were not ready, so the real client
  could not explain them. Pods now carry `lastRestart` (container, reason,
  exit code, time) whenever a container has restarted; a second run
  explained the restarts as exit code 255 at 08:31 UTC on 25 December,
  consistent with the host's container runtime restarting.

- **The SDK could not infer an output schema for `metav1.Condition`**,
  whose timestamps embed `time.Time`. The MCP results use a plain condition
  type.
- **Host load broke a running lab.** An unrelated project's test run made
  the API server time out and Kyverno's webhook drop; the lab was recreated.

## Not validated

- Cursor and other clients; Claude Code was run once, headless (above).
  Usage history from the tenant Prometheus API is covered by the e2e since
  [ADR 0020](adr/0020-tenant-metrics.md).
- Savings on a realistic workload: the lab's sample is idle.
