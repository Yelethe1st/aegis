#!/usr/bin/env python3
"""Real scanner rejection checks. The vulnerable image is built but never run."""
import tempfile
from pathlib import Path
from check import ROOT, OUT, image_scan, secrets_scan, run

run(["docker", "build", "-t", "aegis-vulnerable:fixture", "-f", "security/fixtures/vulnerable/Dockerfile", "."], cwd=ROOT)
if not image_scan("aegis-vulnerable:fixture", "negative-vulnerable"):
    raise SystemExit("FAIL: scanner did not reject the deliberately vulnerable image")
print("PASS: real vulnerable image rejected")
with tempfile.TemporaryDirectory(prefix="aegis-secret-fixture-") as work:
    # A throwaway unregistered key, never used for authentication and never committed.
    key = Path(work) / "throwaway.pem"
    run(["openssl", "genrsa", "-out", key, "2048"])
    if not secrets_scan(Path(work), "negative-secret"):
        raise SystemExit("FAIL: scanner did not detect the throwaway private key")
    sanitized = (OUT / "negative-secret.secrets.json").read_text()
    if "PRIVATE KEY" in sanitized or key.read_text().splitlines()[1] in sanitized:
        raise SystemExit("FAIL: secret material leaked into the artifact")
print("PASS: throwaway secret detected and artifact redacted")
