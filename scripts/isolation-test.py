#!/usr/bin/env python3
"""Destructive only to uniquely named fixtures in the disposable kind-aegis lab.

Require the two sample tenants to contain only their sample application. Run as
administrator: impersonation tests exercise developer privileges, while network
and quota fixtures need permissions deliberately denied to those developers.
"""
import json
import subprocess
import sys
import time
import uuid

TENANTS = ("team-payments", "team-orders")
RUN = "isolation-" + uuid.uuid4().hex[:8]
CREATED = []


def kubectl(*args, data=None, check=True):
    result = subprocess.run(
        ["kubectl", "--context", "kind-aegis", *args],
        input=json.dumps(data) if data is not None else None,
        text=True, capture_output=True, timeout=120,
    )
    if check and result.returncode:
        raise RuntimeError(f"kubectl {' '.join(args)}: {result.stderr.strip()}")
    return result


def get(kind, name, namespace):
    return json.loads(kubectl("-n", namespace, "get", kind, name, "-o", "json").stdout)


def create(obj, actor=None, rejection=None):
    args = ["create", "-f", "-", "-o", "json"]
    if actor:
        args += ["--as", actor]
    result = kubectl(*args, data=obj, check=False)
    if rejection:
        if result.returncode == 0:
            CREATED.append((obj["kind"], obj["metadata"]["name"], obj["metadata"]["namespace"]))
            raise AssertionError(f"unexpected admission: {obj['kind']}")
        if rejection not in result.stderr:
            raise AssertionError(f"wrong rejection: {result.stderr}")
        print(f"PASS admission rejected: {rejection}", flush=True)
        return
    if result.returncode:
        raise RuntimeError(result.stderr)
    CREATED.append((obj["kind"], obj["metadata"]["name"], obj["metadata"]["namespace"]))


def delete(kind, name, namespace):
    kubectl("-n", namespace, "delete", kind, name, "--ignore-not-found", "--timeout=90s")
    CREATED.remove((kind, name, namespace))


def metadata(name, ns):
    return {"name": name, "namespace": ns, "labels": {"aegis-test-run": RUN}}


def application(name, ns):
    return {"apiVersion": "platform.aegis.dev/v1alpha1", "kind": "PlatformApplication",
            "metadata": metadata(name, ns), "spec": {"image": "aegis-hello:dev", "replicas": 0}}


def pod(name, ns, cpu="50m"):
    return {"apiVersion": "v1", "kind": "Pod", "metadata": metadata(name, ns), "spec": {
        "automountServiceAccountToken": False,
        "nodeSelector": {"kubernetes.io/hostname": "aegis-control-plane"},
        "tolerations": [{"key": "node-role.kubernetes.io/control-plane", "operator": "Exists", "effect": "NoSchedule"}],
        "securityContext": {"runAsNonRoot": True, "runAsUser": 10001, "seccompProfile": {"type": "RuntimeDefault"}},
        "containers": [{"name": "probe", "image": "aegis-probe:dev", "imagePullPolicy": "Never",
            "resources": {"requests": {"cpu": cpu, "memory": "16Mi"}, "limits": {"cpu": cpu, "memory": "32Mi"}},
            "securityContext": {"allowPrivilegeEscalation": False, "readOnlyRootFilesystem": True,
                                "capabilities": {"drop": ["ALL"]}}}]}}


def probe(ns, mode, target, converge=False):
    deadline = time.monotonic() + (35 if converge else 0)
    while True:
        result = kubectl("-n", ns, "exec", RUN, "--", "/probe", mode, target, check=False)
        if result.returncode == 0:
            print(result.stdout.strip(), flush=True)
            return
        if time.monotonic() >= deadline:
            raise AssertionError(f"{ns} {mode} {target}: {result.stderr}")
        time.sleep(1)


def access(actor, ns, verb, resource, expected):
    result = kubectl("auth", "can-i", verb, resource, "-n", ns, "--as", actor, check=False)
    answer = result.stdout.strip()
    if answer != expected or result.returncode != (0 if expected == "yes" else 1):
        raise AssertionError(f"unexpected RBAC result for {verb} {resource}: {result.stdout} {result.stderr}")
    print(f"PASS RBAC {actor} {verb} {resource} in {ns}: {answer}", flush=True)


def policy(name, ns, direction, other):
    source = {"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": other}}}
    if direction == "Egress":
        source["podSelector"] = {"matchLabels": {"platform.aegis.dev/application": "hello"}}
        selector = {"matchLabels": {"aegis-test-run": RUN}}
        rule = {"to": [source], "ports": [{"protocol": "TCP", "port": 8080}]}
    else:
        source["podSelector"] = {"matchLabels": {"aegis-test-run": RUN}}
        selector = {"matchLabels": {"platform.aegis.dev/application": "hello"}}
        rule = {"from": [source], "ports": [{"protocol": "TCP", "port": 8080}]}
    return {"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": metadata(name, ns),
            "spec": {"podSelector": selector, "policyTypes": [direction], direction.lower(): [rule]}}


def main():
    # Refuse a populated lab rather than consume its application quota or change its policies.
    for ns in TENANTS:
        apps = json.loads(kubectl("-n", ns, "get", "papp", "-o", "json").stdout)["items"]
        if [a["metadata"]["name"] for a in apps] != ["hello"]:
            raise RuntimeError(f"{ns} must contain only the hello sample; use a fresh lab")
        policies = json.loads(kubectl("-n", ns, "get", "networkpolicy", "-o", "json").stdout)["items"]
        if [p["metadata"]["name"] for p in policies] != ["tenant-isolation"]:
            raise RuntimeError(f"{ns} has unexpected policies; use a fresh lab")
        kubectl("-n", ns, "wait", "--for=condition=Ready", "papp/hello", "--timeout=90s")
        kubectl("-n", ns, "wait", "--for=jsonpath={.status.used.count/platformapplications\\.platform\\.aegis\\.dev}", "quota/tenant-budget", "--timeout=90s")
        create(pod(RUN, ns))
        kubectl("-n", ns, "wait", "--for=condition=Ready", "pod/" + RUN, "--timeout=90s")

    targets = {}
    for ns in TENANTS:
        pods = json.loads(kubectl("-n", ns, "get", "pods", "-l", "platform.aegis.dev/application=hello", "-o", "json").stdout)["items"]
        ready = [p for p in pods if not p["metadata"].get("deletionTimestamp") and any(c["type"] == "Ready" and c["status"] == "True" for c in p["status"].get("conditions", []))]
        server = ready[0]
        if server["spec"]["nodeName"] == get("pod", RUN, ns)["spec"]["nodeName"]:
            raise AssertionError("probe and server must run on different nodes")
        targets[ns] = (f"http://hello.{ns}.svc.cluster.local:8080", f"http://{server['status']['podIP']}:8080")
        for protocol in ("dns-udp", "dns-tcp"):
            probe(ns, protocol, f"hello.{ns}.svc.cluster.local", converge=True)
        for target in targets[ns]:
            probe(ns, "allow", target, converge=True)

    for src, dst in (TENANTS, TENANTS[::-1]):
        actor = f"system:serviceaccount:{src}:developer"
        access(actor, src, "create", "platformapplications", "yes")
        for verb, resource in (("create", "platformapplications"), ("get", "pods"), ("get", "secrets")):
            access(actor, dst, verb, resource, "no")
        for verb, resource in (("create", "deployments"), ("patch", "networkpolicies"), ("patch", "resourcequotas"), ("create", "rolebindings"), ("get", "secrets")):
            access(actor, src, verb, resource, "no")
        create(application(RUN + "-forbidden", dst), actor=actor, rejection="is forbidden")
        for target in targets[dst]:
            probe(src, "deny", target, converge=True)
        # Opening egress alone must still be blocked by the destination's ingress.
        create(policy(RUN + "-egress", src, "Egress", dst))
        for target in targets[dst]:
            probe(src, "deny", target, converge=True)
        # Both explicit grants must succeed: proves routing/server health, not just a timeout.
        create(policy(RUN + "-ingress", dst, "Ingress", src))
        for target in targets[dst]:
            probe(src, "allow", target, converge=True)
        # Revoke ingress after a successful connection, keeping egress open.
        # This proves the destination restriction after its peer grant has converged.
        delete("NetworkPolicy", RUN + "-ingress", dst)
        for target in targets[dst]:
            probe(src, "deny", target, converge=True)
        create(policy(RUN + "-ingress", dst, "Ingress", src))
        for target in targets[dst]:
            probe(src, "allow", target, converge=True)
        # Keeping ingress open while removing egress proves the source's restriction.
        delete("NetworkPolicy", RUN + "-egress", src)
        for target in targets[dst]:
            probe(src, "deny", target, converge=True)
        delete("NetworkPolicy", RUN + "-ingress", dst)

    for ns in TENANTS:
        actor = f"system:serviceaccount:{ns}:developer"
        # Three requested CPUs exceed the tenant's two-CPU aggregate budget.
        create(pod(RUN + "-oversized", ns, cpu="3"), rejection="exceeded quota")
        # Ten application slots include hello; exercise the real count quota.
        for i in range(9):
            create(application(f"{RUN}-{i}", ns), actor=actor)
        create(application(RUN + "-overflow", ns), actor=actor, rejection="exceeded quota")
        # The other tenant's serving path remains available after quota exhaustion.
        other = next(t for t in TENANTS if t != ns)
        probe(other, "allow", targets[other][0])
    print("PASS: both tenants; cross-node DNS/HTTP; independent ingress/egress enforcement; RBAC; CPU and application-count quotas", flush=True)


if __name__ == "__main__":
    failed = False
    try:
        main()
    except Exception as error:
        failed = True
        print(f"FAIL: {error}", file=sys.stderr, flush=True)
    finally:
        for kind, name, ns in reversed(CREATED):
            try:
                kubectl("-n", ns, "delete", kind, name, "--ignore-not-found", "--timeout=90s")
            except Exception as error:
                failed = True
                print(f"CLEANUP FAILED {kind}/{name} in {ns}: {error}", file=sys.stderr)
    sys.exit(1 if failed else 0)
