package descriptor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/OmniTrustILM/connector-standard/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"go.yaml.in/yaml/v3"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

var messagePrinter = message.NewPrinter(language.English)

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
type Violation struct {
	Path    string
	Message string
}

var compiled = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema.V1))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(schemaURL, doc); err != nil {
		return nil, err
	}
	return c.Compile(schemaURL)
})

// ValidateSchema checks raw against the v1 descriptor schema. The violations
// are the places where raw breaks the schema; the error means the check could
// not run.
func ValidateSchema(raw []byte) ([]Violation, error) {
	instance, err := toJSONValue(raw)
	if err != nil {
		return nil, err
	}
	s, err := compiled()
	if err != nil {
		return nil, fmt.Errorf("compile descriptor schema: %w", err)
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

func toJSONValue(raw []byte) (any, error) {
	var value any
	if err := yaml.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("parse %s: %w", FileName, err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("convert %s to JSON: %w", FileName, err)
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
