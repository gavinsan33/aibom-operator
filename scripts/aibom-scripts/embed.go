// Package aibomscripts embeds the scripts instrumented pods run, so the
// operator can publish them as each workload namespace's aibom-scripts
// ConfigMap from the same build as the webhook that injects them.
package aibomscripts

import "embed"

//go:embed *.py
var FS embed.FS
