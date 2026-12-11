#!/usr/bin/env python3
"""Fail-closed local/CI image gates. No registry writes or cluster access."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import tarfile

ROOT = Path(__file__).resolve().parents[2]
TRIVY = ROOT / "bin/trivy"
OUT = ROOT / ".local/security"
VERSION = "0.76.2"
SEVERITIES = {"UNKNOWN", "LOW", "MEDIUM", "HIGH", "CRITICAL"}


def run(args, **kwargs):
    # A user's scanner environment must not silently change CI policy or filters.
    env = {k: v for k, v in os.environ.items() if not k.startswith("TRIVY_")}
    return subprocess.run([str(x) for x in args], check=True, env=env, **kwargs)


def scanner(*args):
    run([TRIVY, "--config", "", "--cache-dir", ROOT / ".local/trivy-cache", *args,
         "--ignorefile", "", "--skip-version-check"], stdout=subprocess.DEVNULL)


def image_findings(report):
    if not isinstance(report, dict) or report.get("SchemaVersion") != 2 or report.get("ArtifactType") != "container_image":
        raise ValueError("Unsupported or incomplete image report")
    results = report.get("Results")
    if not isinstance(results, list) or not all(isinstance(r, dict) for r in results):
        raise ValueError("Malformed scan results")
    if not any(r.get("Type") == "gobinary" and isinstance(r.get("Packages"), list)
               and any(isinstance(p, dict) and p.get("Name") and p.get("Version") for p in r["Packages"])
               for r in results):
        raise ValueError("No Go binary package inventory: refuse an empty/unsupported scan")
    blocked = []
    for result in results:
        vulnerabilities = result.get("Vulnerabilities")
        if vulnerabilities is None:
            vulnerabilities = []
        if not isinstance(vulnerabilities, list) or not all(isinstance(v, dict) for v in vulnerabilities):
            raise ValueError("Malformed vulnerability list")
        for vuln in vulnerabilities:
            severity = vuln.get("Severity")
            if severity not in SEVERITIES or not isinstance(vuln.get("VulnerabilityID"), str) or not vuln["VulnerabilityID"]:
                raise ValueError("Malformed vulnerability finding")
            if severity in {"HIGH", "CRITICAL"}:
                blocked.append({key: vuln.get(key, "") for key in
                                ("VulnerabilityID", "PkgName", "InstalledVersion", "FixedVersion", "Severity")})
    return blocked


def clear_results(name):
    for suffix in ("vulnerabilities.json", "cdx.json", "gate.json", "secrets.json"):
        (OUT / f"{name}.{suffix}").unlink(missing_ok=True)


def image_scan(image, name):
    clear_results(name)
    OUT.mkdir(parents=True, exist_ok=True)
    metadata = json.loads(run(["docker", "image", "inspect", image], capture_output=True, text=True).stdout)[0]
    image_id = metadata["Id"]
    report_path, sbom_path = OUT / f"{name}.vulnerabilities.json", OUT / f"{name}.cdx.json"
    with tempfile.TemporaryDirectory(prefix="aegis-scan-") as work:
        archive = Path(work) / "image.tar"
        # Docker may report a manifest/index ID; bind the scan to the actual config
        # inside the exported archive as well. Never export by the mutable tag.
        run(["docker", "save", image_id, "-o", archive])
        configs = []
        with tarfile.open(archive) as tar:
            manifests = json.load(tar.extractfile("manifest.json"))
            for manifest in manifests:
                config_bytes = tar.extractfile(manifest["Config"]).read()
                config = json.loads(config_bytes)
                if config.get("architecture") == metadata["Architecture"] and config.get("os") == metadata["Os"]:
                    configs.append("sha256:" + hashlib.sha256(config_bytes).hexdigest())
        if len(set(configs)) != 1:
            raise ValueError("Expected exactly one native image config in export")
        config_id = configs[0]
        scanner("image", "--input", archive, "--scanners", "vuln", "--ignore-unfixed=false",
                "--severity", ",".join(sorted(SEVERITIES)), "--list-all-pkgs", "--format", "json",
                "--exit-code", "0", "--output", report_path)
        scanner("image", "--input", archive, "--format", "cyclonedx", "--output", sbom_path)
        with archive.open("rb") as archive_file:
            archive_hash = hashlib.file_digest(archive_file, "sha256").hexdigest()
    report = json.loads(report_path.read_text())
    if report.get("Metadata", {}).get("ImageID") != config_id:
        raise ValueError("Scan image ID does not match the exported image")
    findings = image_findings(report)
    sbom = json.loads(sbom_path.read_text())
    if sbom.get("bomFormat") != "CycloneDX" or not isinstance(sbom.get("components"), list) or not sbom["components"]:
        raise ValueError("Missing CycloneDX package inventory")
    scanner_metadata = json.loads(run([TRIVY, "--cache-dir", ROOT / ".local/trivy-cache", "--version", "--format", "json"], capture_output=True, text=True).stdout)
    inventory = {"image": image, "decision": "blocked" if findings else "passed",
                 "database": scanner_metadata.get("VulnerabilityDB"), "dockerImageID": image_id, "imageConfigDigest": config_id, "archiveSHA256": archive_hash,
                 "architecture": metadata["Architecture"], "scannerVersion": VERSION,
                 "reportCreatedAt": report.get("CreatedAt"), "blockedFindings": findings,
                 "policy": "Reject all HIGH/CRITICAL, including unfixed findings",
                 "sbomSHA256": hashlib.sha256(sbom_path.read_bytes()).hexdigest(),
                 "reportSHA256": hashlib.sha256(report_path.read_bytes()).hexdigest()}
    (OUT / f"{name}.gate.json").write_text(json.dumps(inventory, indent=2) + "\n")
    print(f"{'FAIL' if findings else 'PASS'} {name}: {len(findings)} High/Critical findings; {image_id}", flush=True)
    for f in findings[:10]:
        print(f"  {f['Severity']} {f['VulnerabilityID']} {f['PkgName']} {f['InstalledVersion']} -> {f['FixedVersion'] or 'no fix available'}")
    if len(findings) > 10:
        print(f"  ... {len(findings) - 10} additional findings in the report")
    return bool(findings)


def secrets_scan(path, name):
    (OUT / f"{name}.secrets.json").unlink(missing_ok=True)
    OUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="aegis-secrets-") as work:
        raw = Path(work) / "report.json"
        scanner("fs", "--scanners", "secret", "--secret-config", "", "--exit-code", "0",
                "--skip-dirs", ".git,bin,.local,__pycache__", "--format", "json", "--output", raw, path)
        report = json.loads(raw.read_text())
    # `trivy fs` reports "repository" when the target is a Git work tree.
    if report.get("SchemaVersion") != 2 or report.get("ArtifactType") not in ("filesystem", "repository"):
        raise ValueError("Unsupported or incomplete secret report")
    findings = []
    for result in report.get("Results") or []:
        for secret in result.get("Secrets") or []:
            # Never retain matching text or code excerpts in CI artifacts/logs.
            findings.append({"target": result["Target"], "rule": secret["RuleID"],
                             "severity": secret["Severity"], "line": secret.get("StartLine")})
    (OUT / f"{name}.secrets.json").write_text(json.dumps({"scannerVersion": VERSION, "findings": findings}, indent=2) + "\n")
    print(f"{'FAIL' if findings else 'PASS'} {name}: {len(findings)} secret findings (values omitted)", flush=True)
    return bool(findings)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("all", "image", "secrets"))
    parser.add_argument("--image")
    parser.add_argument("--name", default="custom")
    args = parser.parse_args()
    if not args.name.replace("-", "").isalnum():
        parser.error("name must contain only letters, numbers and hyphens")
    version = json.loads(run([TRIVY, "--version", "--format", "json"], capture_output=True, text=True).stdout)
    if version.get("Version") != VERSION:
        raise ValueError("Run make security-tools to install the pinned scanner")
    if args.command == "image":
        if not args.image:
            parser.error("--image is required")
        return int(image_scan(args.image, args.name))
    if args.command == "secrets":
        return int(secrets_scan(ROOT, "repository"))
    for name in ("controller", "hello", "notes"):
        clear_results(name)
    failed = secrets_scan(ROOT, "repository")
    for name, dockerfile in (("controller", "Dockerfile"), ("hello", "examples/hello/Dockerfile"),
                             ("notes", "examples/notes/Dockerfile")):
        image = f"aegis-{name}:security"
        run(["docker", "build", "-t", image, "-f", dockerfile, "."], cwd=ROOT)
        failed = image_scan(image, name) or failed
    return int(failed)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (ValueError, KeyError, TypeError, AttributeError, OSError, subprocess.CalledProcessError) as error:
        print(f"ERROR: security check incomplete: {error}", file=sys.stderr)
        sys.exit(2)
