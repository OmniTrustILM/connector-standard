package scaffold

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
	"github.com/OmniTrustILM/connector-standard/schema"
)

var wantFiles = []string{
	"Dockerfile",
	"README.md",
	"connector.yaml",
	"deploy/charts/acme-ca-connector/Chart.yaml",
	"deploy/charts/acme-ca-connector/templates/_helpers.tpl",
	"deploy/charts/acme-ca-connector/templates/deployment.yaml",
	"deploy/charts/acme-ca-connector/templates/networkpolicy.yaml",
	"deploy/charts/acme-ca-connector/templates/poddisruptionbudget.yaml",
	"deploy/charts/acme-ca-connector/templates/service.yaml",
	"deploy/charts/acme-ca-connector/values.yaml",
	"deploy/operator/acme-ca-connector.connector.yaml",
	"docs/site/deployment.md",
	"docs/site/integration-guide.md",
	"docs/site/overview.md",
}

func TestWriteCreatesTheFileSet(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "repo")
	got, err := Write(dir, Params{ID: "acme-ca-connector"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, wantFiles) {
		t.Fatalf("written %v, want %v", got, wantFiles)
	}
	for _, rel := range got {
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), leftDelim) || strings.Contains(string(raw), rightDelim) {
			t.Errorf("%s holds a template delimiter", rel)
		}
		if strings.Contains(string(raw), idToken) {
			t.Errorf("%s holds %s", rel, idToken)
		}
	}
}

func TestWriteDescriptorUsesParams(t *testing.T) {
	dir := t.TempDir()
	if _, err := Write(dir, Params{ID: "acme-ca", Name: `Acme "CA" Connector`}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, descriptor.FileName))
	if err != nil {
		t.Fatal(err)
	}
	d, err := descriptor.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	k := d.Spec.Deployment.Kubernetes
	if d.Metadata.ID != "acme-ca" || d.Metadata.Name != `Acme "CA" Connector` || k.Image != "registry.example.com/acme-ca" ||
		k.Chart.Name != "acme-ca" || k.Chart.Path != "deploy/charts/acme-ca" || k.Operator.Manifest != "deploy/operator/acme-ca.connector.yaml" {
		t.Fatalf("descriptor %+v", d)
	}
	chart, err := os.ReadFile(filepath.Join(dir, "deploy/charts/acme-ca/Chart.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct{ Name, Description string }
	if err := yaml.Unmarshal(chart, &c); err != nil || c.Name != "acme-ca" || c.Description != `Acme "CA" Connector` {
		t.Fatalf("Chart.yaml %+v, %v", c, err)
	}
}

func TestWriteNameDefaultsToID(t *testing.T) {
	dir := t.TempDir()
	if _, err := Write(dir, Params{ID: "acme-ca-connector"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, descriptor.FileName))
	d, err := descriptor.Parse(raw)
	if err != nil || d.Metadata.Name != "acme-ca-connector" {
		t.Fatalf("name %q, %v", d.Metadata.Name, err)
	}
}

func TestWriteRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	readme := filepath.Join(dir, "README.md")
	os.WriteFile(readme, []byte("mine"), 0o644)
	os.MkdirAll(filepath.Join(dir, "docs/site"), 0o755)
	os.WriteFile(filepath.Join(dir, "docs/site/overview.md"), []byte("mine"), 0o644)

	_, err := Write(dir, Params{ID: "acme-ca-connector"})
	var conflict *ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("error %v, want a ConflictError", err)
	}
	if want := []string{"README.md", "docs/site/overview.md"}; !reflect.DeepEqual(conflict.Paths, want) {
		t.Fatalf("conflicts %v, want %v", conflict.Paths, want)
	}
	if !strings.Contains(err.Error(), "docs/site/overview.md") {
		t.Fatalf("message %q does not name the file", err)
	}
	if raw, _ := os.ReadFile(readme); string(raw) != "mine" {
		t.Fatal("README.md was overwritten")
	}
	if _, err := os.Stat(filepath.Join(dir, descriptor.FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a file was written despite the conflict")
	}
}

func TestWriteFailsWhenAParentIsAFile(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docs"), []byte("a file"), 0o644)
	_, err := Write(dir, Params{ID: "acme-ca-connector"})
	var conflict *ConflictError
	if err == nil || errors.As(err, &conflict) {
		t.Fatalf("error %v, want an I/O error", err)
	}
	if _, err := os.Stat(filepath.Join(dir, descriptor.FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a file was written despite the error")
	}
}

func TestWriteFailsWhenDirIsNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into read-only directories")
	}
	dir := t.TempDir()
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if _, err := Write(filepath.Join(dir, "repo"), Params{ID: "acme-ca-connector"}); err == nil {
		t.Fatal("no error writing into a read-only directory")
	}
}

func TestWriteRejectsInvalidParams(t *testing.T) {
	for _, p := range []Params{
		{ID: ""},
		{ID: "Acme"},
		{ID: "-acme"},
		{ID: "acme-"},
		{ID: "acme/ca"},
		{ID: "acme_ca"},
		{ID: "acme.ca"},
		{ID: strings.Repeat("a", 54)},
		{ID: "acme", Name: "two\nlines"},
	} {
		dir := t.TempDir()
		if _, err := Write(dir, p); err == nil {
			t.Errorf("%+v: no error", p)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%+v: wrote %d entries", p, len(entries))
		}
	}
}

// The schema allows dots in metadata.id; init is stricter. This test notices
// when the schema pattern changes, so the two can be reviewed together.
func TestSchemaIDPatternIsUnchanged(t *testing.T) {
	var s struct {
		Properties struct {
			Metadata struct {
				Properties struct {
					ID struct {
						Pattern string `json:"pattern"`
					} `json:"id"`
				} `json:"properties"`
			} `json:"metadata"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema.V1, &s); err != nil {
		t.Fatal(err)
	}
	if got, want := s.Properties.Metadata.Properties.ID.Pattern, `^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`; got != want {
		t.Fatalf("schema pattern %q, want %q", got, want)
	}
}

func TestDottedIDIsRejectedWithReason(t *testing.T) {
	_, err := Write(t.TempDir(), Params{ID: "acme.ca"})
	if err == nil || !strings.Contains(err.Error(), "DNS-1123 label") || !strings.Contains(err.Error(), "Kubernetes") {
		t.Fatalf("error %v", err)
	}
}

func TestIDStartingWithDigitIsRejectedWithReason(t *testing.T) {
	for _, id := range []string{"123", "1-connector"} {
		_, err := Write(t.TempDir(), Params{ID: id})
		if err == nil || !strings.Contains(err.Error(), "start with a lower-case letter") || !strings.Contains(err.Error(), "Service") {
			t.Errorf("%s: error %v", id, err)
		}
	}
}

func TestLongestIDIsAccepted(t *testing.T) {
	if _, err := Write(t.TempDir(), Params{ID: strings.Repeat("a", maxIDLength)}); err != nil {
		t.Fatal(err)
	}
}

func TestEveryPageHasATitle(t *testing.T) {
	dir := t.TempDir()
	if _, err := Write(dir, Params{ID: "acme-ca-connector"}); err != nil {
		t.Fatal(err)
	}
	for page, wantTitle := range map[string]bool{"overview.md": true, "deployment.md": true, "integration-guide.md": true} {
		raw, err := os.ReadFile(filepath.Join(dir, "docs/site", page))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.HasPrefix(string(raw), "# "); got != wantTitle {
			t.Errorf("%s starts with an H1: %v, want %v", page, got, wantTitle)
		}
	}
}

func TestDescriptorQuotesIDsThatLookLikeOtherTypes(t *testing.T) {
	for _, id := range []string{"null", "true"} {
		dir := t.TempDir()
		if _, err := Write(dir, Params{ID: id}); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(filepath.Join(dir, descriptor.FileName))
		d, err := descriptor.Parse(raw)
		if err != nil || d.Metadata.ID != id || d.Spec.Deployment.Kubernetes.Chart.Name != id {
			t.Fatalf("%s: descriptor %+v, %v", id, d, err)
		}
		for _, rel := range []string{"deploy/charts/" + id + "/Chart.yaml", "deploy/operator/" + id + ".connector.yaml"} {
			raw, _ := os.ReadFile(filepath.Join(dir, rel))
			var doc struct {
				Name     any `yaml:"name"`
				Metadata struct {
					Name any `yaml:"name"`
				} `yaml:"metadata"`
			}
			if err := yaml.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Name != id && doc.Metadata.Name != id {
				t.Errorf("%s: name is %#v / %#v, want the string %q", rel, doc.Name, doc.Metadata.Name, id)
			}
		}
	}
}

func TestWriteRollsBackAfterAFailedWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into read-only directories")
	}
	for name, readOnly := range map[string]string{"file fails": "docs/site", "directory fails": "docs"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			locked := filepath.Join(dir, readOnly)
			os.MkdirAll(locked, 0o755)
			os.Chmod(locked, 0o555)
			t.Cleanup(func() { os.Chmod(locked, 0o755) })

			var conflict *ConflictError
			if _, err := Write(dir, Params{ID: "acme-ca-connector"}); err == nil || errors.As(err, &conflict) {
				t.Fatalf("error %v, want an I/O error", err)
			}
			var left []string
			filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
				rel, _ := filepath.Rel(dir, p)
				left = append(left, filepath.ToSlash(rel))
				return nil
			})
			want := []string{".", "docs"}
			if readOnly == "docs/site" {
				want = append(want, "docs/site")
			}
			if !reflect.DeepEqual(left, want) {
				t.Fatalf("left %v, want %v", left, want)
			}
		})
	}
}

func TestWriteDoesNotFollowSymlinksOutOfDir(t *testing.T) {
	outside := t.TempDir()
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "docs")); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, Params{ID: "acme-ca-connector"}); err == nil {
		t.Fatal("no error writing through a symlink that leaves the directory")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("wrote %d entries outside the directory", len(entries))
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("left %d entries, want only the symlink", len(entries))
	}
}

func TestWriteRefusesANestedDescriptor(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "legacy"), 0o755)
	os.WriteFile(filepath.Join(dir, "legacy", descriptor.FileName), []byte("x"), 0o644)
	_, err := Write(dir, Params{ID: "acme-ca-connector"})
	if err == nil || !strings.Contains(err.Error(), "legacy/connector.yaml") {
		t.Fatalf("error %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("left %d entries, want only legacy", len(entries))
	}
}

func TestMakeDirCreatesAndRemovesOnlyMissingDirectories(t *testing.T) {
	parent := t.TempDir()
	created, err := makeDir(filepath.Join(parent, "new", "repo"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(parent, "new"), filepath.Join(parent, "new", "repo")}; !reflect.DeepEqual(created, want) {
		t.Fatalf("created %v, want %v", created, want)
	}
	removeDirs(created)
	if _, err := os.Stat(filepath.Join(parent, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the created directories were left behind")
	}
	if _, err := os.Stat(parent); err != nil {
		t.Fatal("an existing directory was removed")
	}
}

func TestGeneratedFilesContent(t *testing.T) {
	dir := t.TempDir()
	if _, err := Write(dir, Params{ID: "acme-ca-connector"}); err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if !strings.Contains(read("Dockerfile"), "USER 65532:65532") {
		t.Error("Dockerfile does not run as the numeric non-root user")
	}
	if !strings.Contains(read("docs/site/deployment.md"), "kubectl rollout restart") {
		t.Error("deployment page does not explain how to roll pods after a Secret changes")
	}
	if !strings.Contains(read("deploy/charts/acme-ca-connector/values.yaml"), `existingSecret: ""`) {
		t.Error("values.yaml has no empty existingSecret")
	}
	var m struct {
		Spec map[string]any `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(read("deploy/operator/acme-ca-connector.connector.yaml")), &m); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"secretRefs", "nodeSelector", "tolerations", "affinity", "securityContext", "strategy", "replicas", "lifecycle"} {
		if _, ok := m.Spec[field]; !ok {
			t.Errorf("operator manifest has no spec.%s", field)
		}
	}
	pdb := m.Spec["lifecycle"].(map[string]any)["podDisruptionBudget"].(map[string]any)
	if pdb["enabled"] != false {
		t.Errorf("operator PDB enabled: %v", pdb["enabled"])
	}
}

func TestRollbackReportsWhatItCouldNotRemove(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "docs"), 0o755)
	os.WriteFile(filepath.Join(dir, "docs", "kept.md"), []byte("x"), 0o644)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	w := &rootWriter{root: root, created: []string{"docs"}}
	if err := w.rollback(); err == nil || !strings.Contains(err.Error(), "docs") {
		t.Errorf("rollback: got %v", err)
	}
	if err := removeDirs([]string{dir}); err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("removeDirs: got %v", err)
	}
}
