package schemacheck

import (
	"reflect"
	"testing"
)

const testURL = "https://example.com/test.schema.json"

const testSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["name"],
  "properties": {
    "name": { "type": "string" },
    "a/b": { "type": "integer" },
    "bind": { "oneOf": [{ "required": ["env"] }, { "required": ["file"] }] }
  }
}`

func TestValidate(t *testing.T) {
	c, err := NewCompiler(map[string][]byte{testURL: []byte(testSchema)})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile(testURL)
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string][]string{
		"name: x\n":                 nil,
		"a/b: 1\n":                  {"/name"},
		"name: 1\n\"a/b\": x\n":     {"/a~1b", "/name"},
		"name: x\nbind: {}\n":       {"/bind"},
		"name: x\nbind: {env: e}\n": nil,
	}
	for raw, want := range tests {
		violations, err := Validate(s, []byte(raw), "test.yaml")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, v := range violations {
			got = append(got, v.Path)
		}
		if len(got) > 1 && got[0] > got[1] {
			got[0], got[1] = got[1], got[0]
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: paths %v, want %v", raw, got, want)
		}
	}
	if _, err := Validate(s, []byte("a: [\n"), "test.yaml"); err == nil {
		t.Error("invalid YAML was accepted")
	}
}

func TestNewCompilerRejectsInvalidJSON(t *testing.T) {
	if _, err := NewCompiler(map[string][]byte{testURL: []byte("{")}); err == nil {
		t.Fatal("invalid JSON was accepted")
	}
}

func TestPointer(t *testing.T) {
	if got := Pointer("spec", "a/b", "c~d", "0"); got != "/spec/a~1b/c~0d/0" {
		t.Fatalf("Pointer = %q", got)
	}
}
