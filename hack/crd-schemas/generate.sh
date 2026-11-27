#!/usr/bin/env bash
# Generates kubeconform JSON schemas from the CRDs in config/crd, using
# kubeconform's openapi2jsonschema.py (the documented approach for CRDs).
# Output: config/schemas/<group>/<kind>_<version>.json, the same layout as the
# datreeio CRDs-catalog, so one schema-location template serves both.
set -euo pipefail
cd "$(dirname "$0")/../.."

commit=6ae8c45bc156ceeb1d421e9b217cfc0c7ba5828d # last change to the script upstream
sha=d145babfbb765004030764e1b4e518bfb7a4bd7f111691a08fa57983b81881f3
script=bin/openapi2jsonschema-${commit:0:12}.py
venv=bin/crd-schemas-venv

mkdir -p bin
if [ ! -f "$script" ]; then
  tmp=$(mktemp)
  curl --fail --silent --show-error --location --retry 3 \
    "https://raw.githubusercontent.com/yannh/kubeconform/$commit/scripts/openapi2jsonschema.py" -o "$tmp"
  [ "$(shasum -a 256 "$tmp" | awk '{print $1}')" = "$sha" ] || { echo 'openapi2jsonschema.py checksum mismatch' >&2; rm -f "$tmp"; exit 1; }
  mv "$tmp" "$script"
fi
if [ ! -x "$venv/bin/python" ]; then
  python3 -m venv "$venv"
  "$venv/bin/pip" install --quiet --disable-pip-version-check --require-hashes -r hack/crd-schemas/requirements.txt
fi

for crd in config/crd/*_*.yaml; do
  group=$(basename "$crd" | cut -d_ -f1)
  mkdir -p "config/schemas/$group"
  # The script writes into the working directory. Deny unknown root fields so
  # schema validation is as strict as `kubectl apply --validate=strict`.
  (cd "config/schemas/$group" && DENY_ROOT_ADDITIONAL_PROPERTIES=1 \
    "$OLDPWD/$venv/bin/python" -I "$OLDPWD/$script" "$OLDPWD/$crd" >/dev/null)
done
echo "Schemas written to config/schemas"
