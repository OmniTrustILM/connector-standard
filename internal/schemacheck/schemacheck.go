// Package schemacheck validates YAML documents against JSON Schemas and
// reports the violations as JSON pointers.
package schemacheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"go.yaml.in/yaml/v3"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

var messagePrinter = message.NewPrinter(language.English)

// Violation is one place where a document breaks a rule; Path is a JSON pointer.
type Violation struct {
	Path    string
	Message string
}

// NewCompiler returns a compiler that knows the given schemas, keyed by URL.
func NewCompiler(resources map[string][]byte) (*jsonschema.Compiler, error) {
	c := jsonschema.NewCompiler()
	for url, raw := range resources {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("read schema %s: %w", url, err)
		}
		if err := c.AddResource(url, doc); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// Validate checks the YAML document raw against s; name labels raw in errors.
// The violations are the places where raw breaks the schema; the error means
// the check could not run.
func Validate(s *jsonschema.Schema, raw []byte, name string) ([]Violation, error) {
	instance, err := toJSONValue(raw, name)
	if err != nil {
		return nil, err
	}
	err = s.Validate(instance)
	if err == nil {
		return nil, nil
	}
	var verr *jsonschema.ValidationError
	if !errors.As(err, &verr) {
		return nil, err
	}
	return collect(verr, nil), nil
}

// CheckDocuments reports raw holding no YAML document or more than one; name
// labels raw in errors.
func CheckDocuments(raw []byte, name string) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return fmt.Errorf("%s is empty", name)
	} else if err != nil {
		return fmt.Errorf("parse %s: %w", name, err)
	}
	err := dec.Decode(&doc)
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return fmt.Errorf("parse %s: %w", name, err)
	}
	return fmt.Errorf("%s must hold exactly one YAML document", name)
}

func toJSONValue(raw []byte, name string) (any, error) {
	var value any
	if err := yaml.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("convert %s to JSON: %w", name, err)
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(encoded))
}

func collect(e *jsonschema.ValidationError, out []Violation) []Violation {
	switch k := e.ErrorKind.(type) {
	case *kind.Required:
		for _, name := range k.Missing {
			out = append(out, Violation{pointer(e.InstanceLocation, name), "missing property " + name})
		}
		return out
	case *kind.AnyOf, *kind.OneOf:
		return append(out, Violation{pointer(e.InstanceLocation), describe(e)})
	}
	if len(e.Causes) == 0 {
		return append(out, Violation{pointer(e.InstanceLocation), describe(e)})
	}
	for _, cause := range e.Causes {
		out = collect(cause, out)
	}
	return out
}

func describe(e *jsonschema.ValidationError) string {
	return e.ErrorKind.LocalizedString(messagePrinter)
}

func pointer(location []string, extra ...string) string {
	return Pointer(append(append([]string{}, location...), extra...)...)
}

var pointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

// Pointer returns the JSON pointer (RFC 6901) to the field the tokens name,
// escaping "~" and "/" inside each token.
func Pointer(tokens ...string) string {
	var b strings.Builder
	for _, t := range tokens {
		b.WriteByte('/')
		b.WriteString(pointerEscaper.Replace(t))
	}
	return b.String()
}
