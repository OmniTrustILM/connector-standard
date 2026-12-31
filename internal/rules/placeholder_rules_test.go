package rules

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

func placeholderContext(t *testing.T, raw string, files map[string]string) *Context {
	t.Helper()
	ctx := &Context{Dir: t.TempDir(), Raw: []byte(raw)}
	for rel, content := range files {
		writeFile(t, filepath.Join(ctx.Dir, rel), content)
	}
	if raw != "" {
		d, err := descriptor.Parse(ctx.Raw)
		if err != nil {
			t.Fatal(err)
		}
		ctx.Descriptor = d
	}
	return ctx
}

func TestLAYOUT003ReportsWhatInitLeaves(t *testing.T) {
	ctx := placeholderContext(t, `metadata:
  vendor: "<Who publishes the connector>"
  keywords: [a, "<b>"]
spec:
  docs: { path: docs/site }
  deployment:
    kubernetes: { image: "registry.example.com:5000/acme" }
`, map[string]string{
		"README.md":                "# Acme\n\n<One paragraph on the connector.>\r\n",
		"docs/site/overview.md":    "# Overview\n\n```text\n<In a code block>\n```\n<What it does.>\n\n<What it does not do.>\n",
		"docs/site/guide/index.md": "<How to install it.>",
		"docs/site/notes.txt":      "<Not a page.>",
	})
	var got []string
	for _, f := range check(t, "LAYOUT-003", ctx) {
		if f.Severity != Warning {
			t.Errorf("%v is not a warning", f)
		}
		got = append(got, f.Path+": "+f.Message)
	}
	want := []string{
		"README.md: placeholders to replace: 1, the first in line 3",
		"/metadata/vendor: the value is a placeholder: replace it",
		"/metadata/keywords/1: the value is a placeholder: replace it",
		"/spec/deployment/kubernetes/image: registry.example.com:5000 is an example registry: name the one that holds the image",
		"docs/site/guide/index.md: placeholders to replace: 1, the first in line 1",
		"docs/site/overview.md: placeholders to replace: 2, the first in line 6",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestLAYOUT003AcceptsAFinishedRepository(t *testing.T) {
	ctx := placeholderContext(t, `metadata:
  description: Works with releases <2.0 and >1.0
spec:
  docs: { path: docs/site }
  deployment:
    kubernetes: { image: hub.example.dev/examples/acme }
`, map[string]string{
		"README.md": "# Acme\n\n<br>\n<https://docs.acme.dev>\n<DETAILS>\n<IMG src=\"logo.svg\">\nUse `<release>`.\n    <An indented code block>\n",
		"docs/site/overview.md": "~~~~\n~~~\n<Still in the block>\n~~~~ yaml\n<Still in the block>\n~~~~\n" +
			"Run `helm install <release name>`.\n",
	})
	if got := check(t, "LAYOUT-003", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestLAYOUT003ReadsOnlyFilesOfTheRepository(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "page.md")
	writeFile(t, outside, "<One paragraph on the connector.>")
	ctx := placeholderContext(t, "", nil)
	readme := filepath.Join(ctx.Dir, "README.md")
	if err := os.Symlink(outside, readme); err != nil {
		t.Fatal(err)
	}
	if got := check(t, "LAYOUT-003", ctx); len(got) != 0 {
		t.Errorf("link out of the repository: %v", got)
	}
	if err := os.Remove(readme); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(readme, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := check(t, "LAYOUT-003", ctx); len(got) != 0 {
		t.Errorf("not a regular file: %v", got)
	}
}

func TestLAYOUT003WithoutDescriptorOrFiles(t *testing.T) {
	ctx := placeholderContext(t, "", map[string]string{"README.md": "<One paragraph on the connector.>"})
	if got := check(t, "LAYOUT-003", ctx); len(got) != 1 {
		t.Errorf("without descriptor: %v", got)
	}
	ctx = placeholderContext(t, "spec: { docs: { path: docs/missing } }", nil)
	if got := check(t, "LAYOUT-003", ctx); len(got) != 0 {
		t.Errorf("without files: %v", got)
	}
}
