// Package openapi embeds the OpenAPI document of the token API.
package openapi

import _ "embed"

//go:embed v1.json
var V1 []byte
