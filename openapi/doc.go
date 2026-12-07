// Package openapi embeds the RoundJob OpenAPI document.
package openapi

import _ "embed"

// Spec is the OpenAPI 3 document.
//
//go:embed openapi.yaml
var Spec []byte
