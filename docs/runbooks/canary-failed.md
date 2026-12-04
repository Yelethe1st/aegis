# Canary failed

An application using the `Canary` strategy is `Ready: False` with reason
`RolloutFailed`. If it stays that way for 15 minutes,
`AegisApplicationNotReady` fires. The previous version is still serving: Argo
Rollouts aborted the canary and scaled it away. See
[canary delivery](../progressive-delivery.md).

1. Read the condition and the Rollout's Events:
   `aegisctl status --name hello --namespace team-payments --diagnose`.
   The message starts with Argo Rollouts' own reason. For example,
   `RolloutAborted: ... Metric "success-rate" assessed Failed` means the
   canary's success rate was below the threshold.
2. Find which gate failed, and what it measured:
   ```sh
   kubectl -n team-payments get analysisruns
   kubectl -n team-payments get analysisrun <name> -o jsonpath='{.status.metricResults}'
   ```
   - A measurement `value` of `[0]` is a failed check. The query returns 1 or
     0, so a failure means the canary's success rate was below
     `minSuccessPercent`, or the canary got no requests at all.
   - `Error` measurements mean Prometheus could not be read, or had no
     series for the canary yet. Four in a row fail the gate.
3. Decide what failed:
   - **The release.** Its 5xx responses were real. Read the canary Pods'
     logs if they are still there. Then fix the code.
   - **No traffic.** Nothing called the application during the pause.
     Either generate traffic during rollouts, or remove `analysis` from this
     application.
   - **No metrics.** Check `/metrics` on the application port, and that the
     target is up in Prometheus:
     `up{namespace="team-payments", application="hello"}`. The application
     must serve `http_requests_total` with a `code` label.
   - **Progress deadline.** The canary Pods never became ready. Look for
     `ImagePullBackOff`, `CrashLoopBackOff` or quota Events in
     `--diagnose`.
4. Recover through Git:
   - Revert the declaration to the image that was serving. Argo Rollouts
     returns to the stable Pods without a canary, and the application is
     Ready within seconds.
   - Or commit a fixed release, which starts a new canary.
   - Do not edit the Rollout. Tenants cannot, and Aegis would overwrite it.
5. If every canary in the cluster fails with `Error` measurements, check the
   platform side:
   - Argo Rollouts: `kubectl -n argo-rollouts logs deployment/argo-rollouts`.
   - Prometheus: `make test-observability` covers it in the lab.
   - The PodMonitor `aegis-system/aegis-applications`.

Lab exercise: `make test-delivery` aborts a deliberately failing release and
recovers it by reverting.
