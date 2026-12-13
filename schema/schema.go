// Package schema holds the JSON Schemas of the connector descriptor and of
// the catalog records.
package schema

import "embed"

// V1 is the JSON Schema of the descriptor format catalog.otilm.com/v1.
//
//go:embed connector.v1.schema.json
var V1 []byte

// Files holds every v1 schema, the descriptor's included, by file name.
//
//go:embed *.v1.schema.json
var Files embed.FS
