# ADR 0002: Argo CD manages application declarations

Status: accepted for the local platform.

Argo CD Core provides Git reconciliation; Aegis continues to reconcile Kubernetes
children. Argo's cache includes only PlatformApplications, and annotation-based
tracking avoids leaking application ownership through workload labels. Each tenant
has an AppProject restricted to its namespace, exact source URL and declaration
kind. Kubernetes RBAC separately restricts Argo to writing declarations in the two
tenants. Argo can read declarations across namespaces for its cache but cannot
write tenant Deployments, Services, RBAC, quotas or NetworkPolicies.

We use Core because this milestone needs the reconciliation engine, not a public
UI, API authentication or SSO. The local platform administrator owns Argo configuration.
Tenant developer identities cannot modify projects or Application definitions.
ApplicationSet remains inactive; multi-cluster and UI/SSO are retained follow-ups.

The reproducible lab uses a read-only Git fixture populated from a real Git
repository through administrator kubectl exec. Published commits use immutable
snapshot directories and an atomic symlink switch. New Git commits drive changes;
uncommitted edits cannot deploy. No external repository is created or pushed.
The fixture is ephemeral and not a production credential/transport architecture.

Automated sync and self-heal make Git authoritative. Rollback means a Git revert,
not changing the Kubernetes object imperatively. Prune is enabled with empty-tree
protection. Argo Application deletion does not cascade automatically; workload
removal must be explicit. Aegis finalizers remain responsible for managed cleanup.

The health adapter checks both observed generations before reporting readiness.
Synced and Healthy are separate concepts: a valid Git commit can describe an invalid
application and correctly produce Synced/Degraded. Native Deployment mechanics
still determine availability; no canary traffic or automatic rollback is claimed.

See the [workflow and official references](../../gitops/README.md) for setup,
recovery, hosted-repository migration and limitations.
