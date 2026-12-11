package descriptor

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/OmniTrustILM/connector-standard/internal/schemacheck"
	"github.com/OmniTrustILM/connector-standard/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

const schemaURL = "https://catalog.otilm.com/schema/connector.v1.schema.json"

// Parse reads a descriptor; fields it does not know are ignored.
func Parse(raw []byte) (*Descriptor, error) {
	var d Descriptor
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("parse %s: %w", FileName, err)
	}
	return &d, nil
}

// CheckDocuments reports a descriptor that holds no YAML document or more than one.
func CheckDocuments(raw []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return fmt.Errorf("%s is empty", FileName)
	} else if err != nil {
		return fmt.Errorf("parse %s: %w", FileName, err)
	}
	err := dec.Decode(&doc)
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return fmt.Errorf("parse %s: %w", FileName, err)
	}
	return fmt.Errorf("%s must hold exactly one YAML document", FileName)
}

// Violation is one place where a descriptor breaks a rule; Path is a JSON pointer.
type Violation = schemacheck.Violation

var compiled = sync.OnceValues(func() (*jsonschema.Schema, error) {
	c, err := schemacheck.NewCompiler(map[string][]byte{schemaURL: schema.V1})
	if err != nil {
		return nil, err
	}
	return c.Compile(schemaURL)
})

// ValidateSchema checks raw against the v1 descriptor schema. The violations
// are the places where raw breaks the schema; the error means the check could
// not run.
func ValidateSchema(raw []byte) ([]Violation, error) {
	s, err := compiled()
	if err != nil {
		return nil, fmt.Errorf("compile descriptor schema: %w", err)
	}
	return schemacheck.Validate(s, raw, FileName)
}

// Pointer returns the JSON pointer (RFC 6901) to the field the tokens name,
// escaping "~" and "/" inside each token.
func Pointer(tokens ...string) string {
	return schemacheck.Pointer(tokens...)
}
