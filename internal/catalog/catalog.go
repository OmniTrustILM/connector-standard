package catalog

import (
	"fmt"
	"io/fs"
	"sync"

	"github.com/OmniTrustILM/connector-standard/internal/schemacheck"
	"github.com/OmniTrustILM/connector-standard/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

// Violation is one place where a record breaks a rule; Path is a JSON pointer.
type Violation = schemacheck.Violation

const schemaBase = "https://catalog.otilm.com/schema/"

var rootSchemas = []string{
	"release-manifest.v1.schema.json",
	"advisory.v1.schema.json",
	"publisher.v1.schema.json",
	"catalog.v1.schema.json",
	"key-list.v1.schema.json",
	"consent.v1.schema.json",
	"index.v1.schema.json",
}

var compiled = sync.OnceValues(func() (map[string]*jsonschema.Schema, error) {
	names, err := fs.Glob(schema.Files, "*.v1.schema.json")
	if err != nil {
		return nil, err
	}
	resources := make(map[string][]byte, len(names))
	for _, name := range names {
		raw, err := fs.ReadFile(schema.Files, name)
		if err != nil {
			return nil, err
		}
		resources[schemaBase+name] = raw
	}
	c, err := schemacheck.NewCompiler(resources)
	if err != nil {
		return nil, err
	}
	schemas := make(map[string]*jsonschema.Schema, len(rootSchemas))
	for _, name := range rootSchemas {
		if schemas[name], err = c.Compile(schemaBase + name); err != nil {
			return nil, fmt.Errorf("compile %s: %w", name, err)
		}
	}
	return schemas, nil
})

// ParseReleaseManifest reads a release manifest; fields it does not know are ignored.
func ParseReleaseManifest(raw []byte) (*ReleaseManifest, error) {
	return parse[ReleaseManifest](raw, "release manifest")
}

// ParseAdvisory reads an advisory; fields it does not know are ignored.
func ParseAdvisory(raw []byte) (*Advisory, error) {
	return parse[Advisory](raw, "advisory")
}

// ParsePublisher reads a publisher record; fields it does not know are ignored.
func ParsePublisher(raw []byte) (*Publisher, error) {
	return parse[Publisher](raw, "publisher record")
}

// ParseCatalog reads catalog.yaml; fields it does not know are ignored.
func ParseCatalog(raw []byte) (*Catalog, error) {
	return parse[Catalog](raw, "catalog.yaml")
}

// ParseKeyList reads keys/keys.yaml; fields it does not know are ignored.
func ParseKeyList(raw []byte) (*KeyList, error) {
	return parse[KeyList](raw, "keys/keys.yaml")
}

// ParseConsentList reads consent.yaml; fields it does not know are ignored.
func ParseConsentList(raw []byte) (*ConsentList, error) {
	return parse[ConsentList](raw, "consent.yaml")
}

// ParseIndex reads index.json; fields it does not know are ignored. It
// decodes as ValidateIndex does: member names are case-sensitive and a
// duplicate member is an error.
func ParseIndex(raw []byte) (*Index, error) {
	return parse[Index](raw, "index.json")
}

// parse decodes raw, which must hold exactly one document.
func parse[T any](raw []byte, name string) (*T, error) {
	if err := schemacheck.CheckDocuments(raw, name); err != nil {
		return nil, err
	}
	var record T
	if err := yaml.Unmarshal(raw, &record); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	return &record, nil
}

// ValidateReleaseManifest checks a release manifest. The violations are the
// places where raw breaks a rule; the error means the check could not run.
func ValidateReleaseManifest(raw []byte) ([]Violation, error) {
	return validate(raw, "release-manifest.v1.schema.json", "release manifest", checkReleaseManifest)
}

// ValidateAdvisory checks an advisory, as ValidateReleaseManifest does.
func ValidateAdvisory(raw []byte) ([]Violation, error) {
	return validate(raw, "advisory.v1.schema.json", "advisory", checkAdvisory)
}

// ValidatePublisher checks a publisher record, as ValidateReleaseManifest does.
func ValidatePublisher(raw []byte) ([]Violation, error) {
	return validate(raw, "publisher.v1.schema.json", "publisher record", checkPublisher)
}

// ValidateCatalog checks catalog.yaml, as ValidateReleaseManifest does.
func ValidateCatalog(raw []byte) ([]Violation, error) {
	return validate(raw, "catalog.v1.schema.json", "catalog.yaml", func(*Catalog) []Violation { return nil })
}

// ValidateKeyList checks keys/keys.yaml, as ValidateReleaseManifest does.
func ValidateKeyList(raw []byte) ([]Violation, error) {
	return validate(raw, "key-list.v1.schema.json", "keys/keys.yaml", checkKeyList)
}

// ValidateConsentList checks consent.yaml, as ValidateReleaseManifest does.
func ValidateConsentList(raw []byte) ([]Violation, error) {
	return validate(raw, "consent.v1.schema.json", "consent.yaml", checkConsentList)
}

// ValidateIndex checks index.json, as ValidateReleaseManifest does.
func ValidateIndex(raw []byte) ([]Violation, error) {
	return validate(raw, "index.v1.schema.json", "index.json", checkIndex)
}

// validate runs the schema, then the checks a schema cannot express. The
// checks run only when raw decodes into T; a shape the schema rejects is
// reported by the schema.
func validate[T any](raw []byte, file, name string, check func(*T) []Violation) ([]Violation, error) {
	schemas, err := compiled()
	if err != nil {
		return nil, fmt.Errorf("compile catalog schemas: %w", err)
	}
	if err := schemacheck.CheckDocuments(raw, name); err != nil {
		return nil, err
	}
	violations, err := schemacheck.Validate(schemas[file], raw, name)
	if err != nil {
		return nil, err
	}
	record, err := parse[T](raw, name)
	if err != nil {
		return violations, nil
	}
	return append(violations, check(record)...), nil
}
