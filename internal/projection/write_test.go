package projection

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

func copyDescriptor(t *testing.T, name string) (string, []byte) {
	t.Helper()
	orig, err := os.ReadFile(filepath.Join("..", "..", "testdata", "descriptors", "valid", name))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), descriptor.FileName)
	if err := os.WriteFile(path, orig, 0o640); err != nil {
		t.Fatal(err)
	}
	return path, orig
}

var written = descriptor.Capabilities{
	V1: &descriptor.V1{FunctionGroups: []descriptor.FunctionGroup{{Code: "authorityProvider", Kinds: []string{"A", "B"}}}},
	V2: &descriptor.V2{Interfaces: []descriptor.Interface{
		{Code: "authority", Version: "v3", Features: []string{"x"}},
		{Code: "info", Version: "v2", Features: []string{}},
	}},
}

func TestWriteKeepsCommentsAndOrder(t *testing.T) {
	path, orig := copyDescriptor(t, "example-authority-connector.yaml")
	if err := WriteCapabilities(path, written); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before, after := strings.Split(string(orig), "\n"), strings.Split(string(got), "\n")
	start := indexOf(before, "  capabilities:")
	end := indexOf(before, "  compatibility:")
	tail := len(before) - end
	if !reflect.DeepEqual(before[:start], after[:start]) {
		t.Fatal("lines before capabilities changed")
	}
	if !reflect.DeepEqual(before[end:], after[len(after)-tail:]) {
		t.Fatal("lines after capabilities changed")
	}
	d, err := descriptor.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(Normalize(d.Spec.Capabilities), Normalize(written)) {
		t.Fatalf("got %+v", d.Spec.Capabilities)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v, %v", info.Mode(), err)
	}
}

func indexOf(lines []string, prefix string) int {
	for i, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return i
		}
	}
	return -1
}

func TestWriteThenDiffIsEmpty(t *testing.T) {
	path, _ := copyDescriptor(t, "example-authority-connector.yaml")
	if err := WriteCapabilities(path, written); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	d, err := descriptor.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if diff := Diff(d.Spec.Capabilities, written); len(diff) != 0 {
		t.Fatalf("%v", diff)
	}
}

func TestWriteInsertsMissingCapabilities(t *testing.T) {
	path := filepath.Join(t.TempDir(), descriptor.FileName)
	src := "apiVersion: catalog.otilm.com/v1\nkind: Connector\n# keep\nspec:\n  compatibility:\n    platform: \"^2.0.0\"\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteCapabilities(path, written); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	got := string(b)
	if !strings.HasPrefix(got, "apiVersion: catalog.otilm.com/v1\nkind: Connector\n# keep\nspec:\n  capabilities:\n") ||
		!strings.HasSuffix(got, "  compatibility:\n    platform: \"^2.0.0\"\n") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestWriteReplacesCapabilitiesLastInSpec(t *testing.T) {
	path := filepath.Join(t.TempDir(), descriptor.FileName)
	src := "spec:\n  capabilities:\n    v1:\n      functionGroups: []\nother: 1\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteCapabilities(path, written); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasSuffix(string(b), "other: 1\n") || strings.Contains(string(b), "functionGroups: []") {
		t.Fatalf("got:\n%s", b)
	}
}

func TestWriteWithoutSpecIsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), descriptor.FileName)
	if err := os.WriteFile(path, []byte("kind: Connector\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteCapabilities(path, written); err == nil {
		t.Fatal("no error")
	}
	if err := WriteCapabilities(filepath.Join(t.TempDir(), "missing.yaml"), written); err == nil {
		t.Fatal("no error for missing file")
	}
}

func writeSource(t *testing.T, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), descriptor.FileName)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readCapabilities(t *testing.T, path string) descriptor.Capabilities {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Spec struct {
			Capabilities descriptor.Capabilities `yaml:"capabilities"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatalf("invalid yaml: %v\n%s", err, b)
	}
	return doc.Spec.Capabilities
}

func TestWriteReplacesFlowEmptyCapabilities(t *testing.T) {
	path := writeSource(t, "spec:\n  capabilities: {}\n  compatibility:\n    platform: x\n")
	if err := WriteCapabilities(path, written); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(Normalize(readCapabilities(t, path)), Normalize(written)) {
		t.Fatal("round trip failed")
	}
	b, _ := os.ReadFile(path)
	if !strings.HasSuffix(string(b), "  compatibility:\n    platform: x\n") {
		t.Fatalf("got:\n%s", b)
	}
}

func TestWriteEmptyThenNonEmpty(t *testing.T) {
	path, _ := copyDescriptor(t, "example-authority-connector.yaml")
	for _, c := range []descriptor.Capabilities{{}, written, {}, written} {
		if err := WriteCapabilities(path, c); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(Normalize(readCapabilities(t, path)), Normalize(c)) {
			t.Fatalf("round trip failed for %+v", c)
		}
	}
}

func TestWriteKeepsKeyLineComment(t *testing.T) {
	path := writeSource(t, "spec:\n  capabilities: # note\n    v1:\n      functionGroups: []\n  other: 1\n")
	if err := WriteCapabilities(path, written); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "spec:\n  capabilities: # note\n") || !strings.HasSuffix(string(b), "  other: 1\n") {
		t.Fatalf("got:\n%s", b)
	}
}

func TestWriteRefusesToWriteBrokenYAML(t *testing.T) {
	src := "spec:\n  capabilities: [\n"
	path := writeSource(t, src)
	if err := WriteCapabilities(path, written); err == nil {
		t.Fatal("no error")
	}
	if b, _ := os.ReadFile(path); string(b) != src {
		t.Fatal("file changed")
	}
}

func TestWriteReplacesMultilineFlowCapabilities(t *testing.T) {
	path := writeSource(t, "spec:\n  capabilities: {\n    v1: {functionGroups: []}\n  }\n  other: 1\n")
	if err := WriteCapabilities(path, written); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(Normalize(readCapabilities(t, path)), Normalize(written)) {
		t.Fatal("round trip failed")
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "spec:\n  capabilities:\n") || !strings.HasSuffix(string(b), "\n  other: 1\n") || strings.Contains(string(b), "}") {
		t.Fatalf("got:\n%s", b)
	}
}

func TestWriteReplacesMultilineFlowWithQuotedBrackets(t *testing.T) {
	src := "spec:\n  capabilities: [ # note }\n    \"a]\\\"}\", 'b]''}',\n  ]\n  other: 1\n"
	path := writeSource(t, src)
	if err := WriteCapabilities(path, written); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasSuffix(string(b), "\n  other: 1\n") || strings.Contains(string(b), "note") || strings.Contains(string(b), "\n  ]") {
		t.Fatalf("got:\n%s", b)
	}
}

func TestWriteRefusesFlowStyleSpec(t *testing.T) {
	for _, src := range []string{
		"spec:\n  {capabilities: {}, compatibility: {platform: x}}\n",
		"spec: {capabilities: {}, compatibility: {platform: x}}\n",
		"{spec: {capabilities: {}, compatibility: {platform: x}}}\n",
	} {
		path := writeSource(t, src)
		err := WriteCapabilities(path, written)
		if err == nil || !strings.Contains(err.Error(), "block style") {
			t.Errorf("%q: got %v", src, err)
		}
		if b, _ := os.ReadFile(path); string(b) != src {
			t.Errorf("%q: file changed to %q", src, b)
		}
	}
}

func TestVerifiedRefusesLostSiblings(t *testing.T) {
	src := []byte("spec:\n  capabilities: {}\n  other: 1\n")
	if _, err := verified(src, []string{"spec:", "  capabilities: {}", ""}, descriptor.Capabilities{}); err == nil || !strings.Contains(err.Error(), "outside spec.capabilities") {
		t.Fatalf("got %v", err)
	}
	if _, err := verified(src, []string{"spec:", "  capabilities: {}", "  other: 1", ""}, descriptor.Capabilities{}); err != nil {
		t.Fatal(err)
	}
}

func TestWriteKeepsFieldsAfterApostropheInPlainScalar(t *testing.T) {
	path := writeSource(t, "spec:\n  capabilities: {\n    v1: {functionGroups: [{code: a, kinds: [CA's, \"b\"]}]}\n  }\n  other: 1\n")
	if err := WriteCapabilities(path, written); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.HasSuffix(string(b), "\n  other: 1\n") || strings.Contains(string(b), "CA's") {
		t.Fatalf("got:\n%s", b)
	}
}

func TestFlowEndWithoutClosingBracket(t *testing.T) {
	value := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle, Line: 1, Column: 15}
	if _, ok := flowEnd([]string{"  capabilities: {a: 1", "  other: 1"}, value); ok {
		t.Fatal("found an end that is not there")
	}
}

func TestWriteReplacesExplicitNullCapabilities(t *testing.T) {
	for _, header := range []string{"capabilities: null # observed", "capabilities: ~ # observed"} {
		path := writeSource(t, "spec:\n  "+header+"\n  other: 1\n")
		if err := WriteCapabilities(path, written); err != nil {
			t.Fatalf("%s: %v", header, err)
		}
		b, _ := os.ReadFile(path)
		if !strings.HasPrefix(string(b), "spec:\n  capabilities: # observed\n") || !strings.HasSuffix(string(b), "  other: 1\n") {
			t.Fatalf("got:\n%s", b)
		}
	}
}

func TestWriteRefusesASymlinkedDescriptor(t *testing.T) {
	target, orig := copyDescriptor(t, "example-authority-connector.yaml")
	link := filepath.Join(t.TempDir(), descriptor.FileName)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteCapabilities(link, written); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != string(orig) {
		t.Error("the target was changed")
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced")
	}
}
