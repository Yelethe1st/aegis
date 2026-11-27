// Package schemas embeds the kubeconform JSON schemas generated from
// config/crd by hack/crd-schemas/generate.sh (run by make manifests).
// Files follow the datreeio CRDs-catalog layout: <group>/<kind>_<version>.json.
package schemas

import "embed"

// LocationTemplate is the kubeconform schema-location template, relative to
// the root of FS (or of this directory on disk).
const LocationTemplate = "{{ .Group }}/{{ .ResourceKind }}_{{ .ResourceAPIVersion }}.json"

//go:embed */*.json
var FS embed.FS
