# Security policy

## Supported versions

Aegis is pre-1.0 (`platform.aegishq.dev/v1alpha1`). Only the latest commit on
`main` receives security fixes. There are no release branches yet.

## Reporting a vulnerability

Please do **not** open a public issue, pull request or discussion for a
suspected vulnerability.

Report it privately through GitHub: on the repository's **Security** tab,
choose **Report a vulnerability**. This opens a private security advisory
that only the maintainer can see. Include:

- the affected component (controller, `aegisctl`, manifests, policies, CI);
- the commit you tested;
- steps to reproduce, and the impact you observed or expect.

Do not include real credentials, tokens or other secrets in the report. If a
secret is part of the issue, describe where it appears instead.

You can expect an acknowledgement within 7 days. Fixes are developed in a
private advisory and published with a credit to the reporter, unless you ask
not to be named.

## Scope

In scope:

- the Aegis controller and its RBAC;
- `aegisctl`, including its read-only guarantee;
- tenant isolation (RBAC, quotas, NetworkPolicy, Kyverno admission policy);
- the CI workflow and the published images.

Out of scope: vulnerabilities in upstream projects (Kubernetes, Kind, Calico,
Argo CD, Kyverno, Trivy). Report those to the upstream project. Also out of
scope: the local Kind lab's deliberately reduced settings, such as single
replicas and local `aegis.local/` images, which are documented in the
[security docs](docs/security/).
