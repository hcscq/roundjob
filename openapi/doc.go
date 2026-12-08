// Package openapi embeds the RoundJob OpenAPI document.
package openapi

import (
	_ "embed"

	"sigs.k8s.io/yaml"
)

// Spec is the OpenAPI 3 document.
//
//go:embed openapi.yaml
var Spec []byte

// SpecJSON is Spec converted once at process start. Request handlers write
// these bytes instead of parsing YAML on every /openapi.json call.
var SpecJSON = mustJSON(Spec)

func mustJSON(src []byte) []byte {
	b, err := yaml.YAMLToJSON(src)
	if err != nil {
		panic("openapi.yaml: " + err.Error())
	}
	return b
}
