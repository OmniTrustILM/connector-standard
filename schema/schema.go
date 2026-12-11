// Package schema holds the JSON Schema of the connector descriptor.
package schema

import _ "embed"

// V1 is the JSON Schema of the descriptor format catalog.otilm.com/v1.
//
//go:embed connector.v1.schema.json
var V1 []byte
