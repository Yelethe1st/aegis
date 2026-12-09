# Runbook: scanning alerts

Alerts from Trivy Operator's findings in running workloads
(`config/scanning/rules.yaml`, ADR 0019). Every finding alert carries the
workload's `namespace` (the tenant), `resource_kind` and `resource_name`.

Reports never contain a secret's value. Do not copy a credential into a
ticket, chat or log while handling these alerts.

## AegisExposedSecret

An image running in the named workload contains something that matches a
secret rule: a private key, a cloud access key, a token.

1. **Rotate first.** Treat the credential as leaked: anyone who can pull
   the image has it. Find the rule and file, not the value:

   ```sh
   kubectl -n <namespace> get exposedsecretreports
   kubectl -n <namespace> get exposedsecretreport <name> \
     -o jsonpath='{range .report.secrets[*]}{.ruleID}{"\t"}{.severity}{"\t"}{.target}{"\n"}{end}'
   ```

   Tenants can run both commands in their own namespace.
2. **Rebuild without it.** Deliver the credential at run time instead,
   through `spec.secrets` ([secrets guide](../secrets.md)), and release a new
   image through the tenant's release workflow.
3. **If it is a false positive** (a test fixture, a public key, a sample),
   remove the file from the image anyway, or ask the platform team to add a
   Trivy secret-scanning allow rule with a reason.

The alert resolves 30 minutes after the workload stops running the image.

## AegisCriticalVulnerability

An image running in the named workload has critical vulnerabilities, for at
least 15 minutes.

1. List them with their fixed versions:

   ```sh
   kubectl -n <namespace> get vulnerabilityreports
   kubectl -n <namespace> get vulnerabilityreport <name> \
     -o jsonpath='{range .report.vulnerabilities[?(@.severity=="CRITICAL")]}{.vulnerabilityID}{"\t"}{.resource}{"\t"}{.installedVersion}{" -> "}{.fixedVersion}{"\n"}{end}'
   ```

2. Upgrade the package or base image, release a new image, and update the
   application's `spec.image` through Git.
3. If no fix exists yet, record the decision and its owner. The alert keeps
   firing until the image no longer has the finding.

## AegisScannerDown

Prometheus has not scraped Trivy Operator for 15 minutes. Running workloads
are not being rescanned, and the two alerts above cannot fire.

```sh
kubectl -n trivy-system get pods
kubectl -n trivy-system logs deployment/trivy-operator --tail=100
kubectl -n trivy-system get jobs
```

Scan jobs that keep failing usually cannot reach an image registry or
Trivy's database registry (`mirror.gcr.io`): check the cluster's egress.
