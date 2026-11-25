#!/usr/bin/env python3
"""Local-only GitOps fixture and integration test. Never pushes to a remote repo."""
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import uuid

ROOT = Path(__file__).resolve().parents[1]
STATE = ROOT / ".local" / "gitops"
REPO = STATE / "repo"
PAYMENTS = REPO / "environments/dev/team-payments/application.yaml"
APPS = ("aegis-payments-dev", "aegis-orders-dev")


def run(args, data=None, check=True, cwd=None):
    p = subprocess.run(args, input=data, text=True, capture_output=True, cwd=cwd, timeout=120)
    if check and p.returncode:
        raise RuntimeError(f"{' '.join(map(str, args))}: {p.stderr.strip()}")
    return p


def k(*args, data=None, check=True):
    return run(["kubectl", "--context", "kind-aegis", *args], data=data, check=check)


def git(*args):
    return run(["git", "-C", str(REPO), *args]).stdout.strip()


def get(kind, name, ns="argocd"):
    return json.loads(k("-n", ns, "get", kind, name, "-o", "json").stdout)


def refresh():
    for app in APPS:
        k("-n", "argocd", "annotate", "application", app, "argocd.argoproj.io/refresh=hard", "--overwrite", check=False)


def seed():
    if (REPO / ".git").is_dir():
        print(f"Keeping existing fixture history in {REPO}")
        return
    if REPO.exists():
        raise RuntimeError(f"Refusing to overwrite non-repository {REPO}")
    REPO.mkdir(parents=True)
    shutil.copytree(ROOT / "gitops/environments", REPO / "environments")
    git("init", "--initial-branch=main")
    git("config", "user.name", "Aegis local lab")
    git("config", "user.email", "lab@aegis.invalid")
    git("config", "commit.gpgsign", "false")
    git("add", ".")
    git("commit", "-m", "Declare both Aegis development applications")
    print(f"Created local Git fixture: {git('rev-parse', 'HEAD')}")


def publish():
    if not (REPO / ".git").is_dir():
        raise RuntimeError("Run make gitops-up first")
    if git("symbolic-ref", "--short", "HEAD") != "main":
        raise RuntimeError("The local Applications follow main; switch to main before publishing")
    if git("status", "--porcelain"):
        raise RuntimeError("Commit fixture changes before publishing; uncommitted changes are not deployed")
    # Clone committed history into an immutable directory; switch HEAD atomically.
    # Only administrators can upload: the Git daemon does not enable receive-pack.
    revision = git("rev-parse", "HEAD")
    with tempfile.TemporaryDirectory(prefix="aegis-git-") as temp:
        name = "revision-" + revision
        bare = Path(temp) / name
        run(["git", "clone", "--bare", "--no-hardlinks", str(REPO), str(bare)])
        upload = "upload-" + uuid.uuid4().hex
        archive = io.BytesIO()
        with tarfile.open(fileobj=archive, mode="w") as tar:
            tar.add(bare, arcname=upload)
        p = subprocess.run(["kubectl", "--context", "kind-aegis", "-n", "argocd", "exec", "-i", "deployment/aegis-git", "--", "tar", "xf", "-", "-C", "/git"], input=archive.getvalue(), capture_output=True, timeout=120)
        if p.returncode:
            raise RuntimeError(p.stderr.decode())
        k("-n", "argocd", "exec", "deployment/aegis-git", "--", "sh", "-ec",
          'if [ -d "/git/$1" ]; then rm -rf "/git/$2"; else mv "/git/$2" "/git/$1"; fi; '
          'ln -sfn "$1" /git/next.git; mv -Tf /git/next.git /git/repo.git', "sh", name, upload)
    refresh()
    print(f"Published local commit {revision}", flush=True)
    return revision


def eventually(description, predicate, timeout=180):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        value = predicate()
        if value is True:
            print(f"PASS {description}", flush=True)
            return
        last = value
        time.sleep(2)
    raise AssertionError(f"Timed out: {description}; last state: {last}")


def wait(revision=None, health="Healthy"):
    revision = revision or git("rev-parse", "HEAD")
    for app in APPS:
        wanted_health = health if app == APPS[0] else "Healthy"
        def ready():
            status = get("application", app).get("status", {})
            sync = status.get("sync", {})
            return (sync.get("revision") == revision and sync.get("status") == "Synced"
                    and status.get("health", {}).get("status") == wanted_health) or status
        eventually(f"{app}: commit {revision[:8]} Synced/{wanted_health}", ready, timeout=240)


def change_replicas(value):
    text = PAYMENTS.read_text()
    import re
    updated, count = re.subn(r"(?m)^  replicas: \d+$", f"  replicas: {value}", text)
    if count != 1:
        raise RuntimeError("Expected one replica field in the fixture")
    PAYMENTS.write_text(updated)


def commit(message):
    git("add", ".")
    git("commit", "-m", message)
    return publish()


def test():
    initial = git("rev-parse", "HEAD")
    if git("status", "--porcelain") or "  replicas: 1\n" not in PAYMENTS.read_text():
        raise RuntimeError("Integration test requires a clean fixture with one payment replica")
    wait(initial)
    try:
        # Argo must lack permission to write children even if its project is misconfigured.
        actor = "system:serviceaccount:argocd:argocd-application-controller"
        for ns, resource, expected in (("team-payments", "platformapplications", "yes"), ("team-orders", "platformapplications", "yes"), ("default", "platformapplications", "no"), ("team-payments", "deployments", "no"), ("team-payments", "services", "no")):
            p = k("auth", "can-i", "create", resource, "-n", ns, "--as", actor, check=False)
            if p.stdout.strip() != expected or p.returncode != (0 if expected == "yes" else 1):
                raise AssertionError(f"Unexpected Argo RBAC: {resource} {ns}: {p.stdout} {p.stderr}")
            print(f"PASS Argo write {resource} in {ns}: {expected}", flush=True)
        change_replicas(2)
        changed = commit("Scale payments to two replicas")
        wait(changed)
        eventually("Git commit scaled the generated Deployment", lambda: get("deployment", "hello", "team-payments")["spec"]["replicas"] == 2)
        # Change only CR desired state: Argo repairs it from Git, then Aegis converges.
        k("-n", "team-payments", "patch", "papp", "hello", "--type=merge", "-p", '{"spec":{"replicas":3}}')
        refresh()
        eventually("Argo corrected declaration drift", lambda: get("papp", "hello", "team-payments")["spec"]["replicas"] == 2)
        wait(changed)
        # Invalid resources are admitted structurally but rejected by Aegis validation.
        good = PAYMENTS.read_text()
        PAYMENTS.write_text(good + '  resources:\n    requests: {cpu: "2"}\n    limits: {cpu: "1"}\n')
        invalid = commit("Exercise an invalid resource declaration")
        wait(invalid, health="Degraded")
        git("revert", "--no-edit", "HEAD")
        recovered = publish()
        wait(recovered)
        # Git revert, not an imperative Argo rollback, remains the source of truth.
        git("revert", "--no-edit", changed)
        reverted = publish()
        wait(reverted)
        eventually("Git revert restored one replica", lambda: get("deployment", "hello", "team-payments")["spec"]["replicas"] == 1)
        # Keep hello in the tree while adding/removing a second declaration.
        # This exercises prune plus Aegis finalization without an empty sync set.
        extra = PAYMENTS.parent / "prune-check.yaml"
        extra.write_text(PAYMENTS.read_text().replace("name: hello", "name: gitops-prune-check").replace("replicas: 1", "replicas: 0"))
        kustomization = PAYMENTS.parent / "kustomization.yaml"
        kustomization.write_text(kustomization.read_text().replace("[application.yaml]", "[application.yaml, prune-check.yaml]"))
        added = commit("Add temporary application for prune validation")
        wait(added)
        get("deployment", "gitops-prune-check", "team-payments")
        git("revert", "--no-edit", "HEAD")
        removed = publish()
        wait(removed)
        for kind in ("papp", "deployment", "service"):
            def gone():
                result = k("-n", "team-payments", "get", kind, "gitops-prune-check", check=False)
                return (result.returncode != 0 and "NotFound" in result.stderr) or result.stdout + result.stderr
            eventually(f"Git prune removed {kind} and finalized cleanup", gone)
        test_project_denials()
        # Argo's tracked resource set contains declarations, never generated children.
        for app in APPS:
            resources = get("application", app)["status"].get("resources", [])
            if len(resources) != 1 or resources[0]["kind"] != "PlatformApplication":
                raise AssertionError(f"Unexpected tracked resources: {resources}")
        print("PASS GitOps: commits, self-heal, Degraded health, Git revert, prune, project denials, ownership boundary", flush=True)
    except Exception:
        # Restore the initial tree in a new auditable commit; never reset history.
        git("restore", "--source", initial, "--staged", "--worktree", ".")
        if git("status", "--porcelain"):
            git("commit", "-m", "Restore fixture after failed integration test")
        publish()
        raise


def test_project_denials():
    base = get("application", APPS[0])["spec"]
    for suffix, modify in (
        ("destination", lambda s: s["destination"].update(namespace="team-orders")),
        ("source", lambda s: s["source"].update(repoURL="https://example.invalid/not-approved.git")),
    ):
        spec = json.loads(json.dumps(base))
        spec.pop("syncPolicy", None)
        modify(spec)
        name = "aegis-denied-" + suffix
        obj = {"apiVersion": "argoproj.io/v1alpha1", "kind": "Application", "metadata": {"name": name, "namespace": "argocd"}, "spec": spec}
        k("create", "-f", "-", data=json.dumps(obj))
        try:
            def denied():
                conditions = get("application", name).get("status", {}).get("conditions", [])
                needle = "allowed destinations" if suffix == "destination" else "not permitted"
                return any(c["type"] == "InvalidSpecError" and needle in c.get("message", "") for c in conditions) or conditions
            eventually(f"AppProject rejects unapproved {suffix}", denied)
        finally:
            k("-n", "argocd", "delete", "application", name, "--wait=false")


if __name__ == "__main__":
    os.chdir(ROOT)
    commands = {"seed": seed, "publish": publish, "wait": wait, "test": test}
    try:
        if len(sys.argv) != 2 or sys.argv[1] not in commands:
            raise RuntimeError("usage: gitops.py {seed|publish|wait|test}")
        commands[sys.argv[1]]()
    except Exception as error:
        print(f"FAIL: {error}", file=sys.stderr)
        sys.exit(1)
