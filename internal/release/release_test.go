package release

import (
	"context"
	"crypto/ecdsa"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/registry"
	"github.com/OmniTrustILM/connector-standard/internal/registry/registrytest"
)

const (
	commit  = "0123456789abcdef0123456789abcdef01234567"
	appRepo = "example/example-authority-connector"
	sidecar = "example/example-sidecar"
	chart   = "charts/example-authority-connector"
)

type fixture struct {
	reg                   *registrytest.Registry
	priv                  *ecdsa.PrivateKey
	key                   registry.Key
	image, sidecar, chart v1.Hash
	dir                   string
}

// newFixture pushes a signed image (amd64 and arm64), companion image and
// chart, and writes the repository with the registry's host.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{reg: registrytest.New(t)}
	var pub []byte
	f.priv, pub = registrytest.NewKey(t)
	var err error
	if f.key, err = registry.ParseKey(pub); err != nil {
		t.Fatal(err)
	}
	f.image = f.reg.PushIndex(t, appRepo+":1.2.0", "amd64", "arm64")
	f.reg.Sign(t, appRepo, f.image, f.priv)
	f.sidecar = f.reg.PushIndex(t, sidecar+":2.0.0", "amd64", "arm64")
	f.reg.Sign(t, sidecar, f.sidecar, f.priv)
	f.chart = f.reg.PushChart(t, chart+":1.2.0")
	f.reg.Sign(t, chart, f.chart, f.priv)
	f.dir = repo(t, f.reg.Host)
	return f
}

func repo(t *testing.T, host string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/release/repo")); err != nil {
		t.Fatal(err)
	}
	editDescriptor(t, dir, "REGISTRY", host)
	return dir
}

func editDescriptor(t *testing.T, dir, old, replacement string) {
	t.Helper()
	path := filepath.Join(dir, "connector.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(raw), old, replacement)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) options() Options {
	return Options{
		Dir:             f.dir,
		Publisher:       "example",
		Version:         "1.2.0",
		ChartVersion:    "1.2.0",
		ChartRepository: "oci://" + f.reg.Host + "/charts/",
		Source: catalog.Source{
			Repository: "https://git.example.com/example/example-authority-connector",
			Commit:     commit, Tag: "v1.2.0", Date: "2026-01-02T03:04:05Z", Visibility: "public",
		},
		CreatedBy: "connector-check test",
	}
}

func (f *fixture) build(t *testing.T, opts Options, keys ...registry.Key) (*catalog.ReleaseManifest, error) {
	t.Helper()
	if len(keys) == 0 {
		keys = []registry.Key{f.key}
	}
	return Build(context.Background(), opts, registry.New(keys))
}

func TestBuildHappyPath(t *testing.T) {
	f := newFixture(t)
	notes, err := os.ReadFile("../../testdata/release/notes.md")
	if err != nil {
		t.Fatal(err)
	}
	opts := f.options()
	opts.Notes = string(notes)
	m, err := f.build(t, opts)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "example-authority-connector" || m.Publisher != "example" || m.Version != "1.2.0" || m.Docs != (catalog.Docs{Commit: commit, Path: "docs/site"}) {
		t.Errorf("header %+v", m)
	}
	img := m.Artifacts.Image
	if img.Ref != f.reg.Host+"/"+appRepo || img.Tag != "1.2.0" || img.Digest != f.image.String() || len(img.Platforms) != 2 {
		t.Errorf("image %+v", img)
	}
	comp := m.Artifacts.CompanionImages
	if len(comp) != 1 || comp[0].Name != f.reg.Host+"/"+sidecar+":2.0.0" || comp[0].Tag != "2.0.0" || comp[0].Digest != f.sidecar.String() {
		t.Errorf("companion images %+v", comp)
	}
	want := catalog.Chart{Ref: "oci://" + f.reg.Host + "/" + chart, Version: "1.2.0", Digest: f.chart.String()}
	if *m.Artifacts.Chart != want {
		t.Errorf("chart %+v, want %+v", *m.Artifacts.Chart, want)
	}
	if m.Signatures.Image.KeyID != f.key.ID || m.Signatures.Chart.KeyID != f.key.ID || m.Signatures.CompanionImages[0].KeyID != f.key.ID {
		t.Errorf("signatures %+v", m.Signatures)
	}
	if m.Icon == nil || m.Icon.MediaType != "image/svg+xml" || m.Icon.Data == "" {
		t.Errorf("icon %+v", m.Icon)
	}
	if len(m.Changes) != 2 || strings.Contains(m.ReleaseNotes, "ilm:changes") {
		t.Errorf("notes %q, changes %+v", m.ReleaseNotes, m.Changes)
	}
	checkEncoding(t, m)
}

// checkEncoding checks that m encodes the same twice, with the keys in order.
func checkEncoding(t *testing.T, m *catalog.ReleaseManifest) {
	t.Helper()
	raw, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Encode(m)
	if err != nil || string(again) != string(raw) {
		t.Error("encoding is not stable")
	}
	if !strings.HasPrefix(string(raw), "apiVersion: catalog.otilm.com/v1\nkind: ReleaseManifest\npublisher: example\n") {
		t.Errorf("key order:\n%s", raw)
	}
}

func TestBuildRefusals(t *testing.T) {
	f := newFixture(t)
	_, otherPub := registrytest.NewKey(t)
	otherKey, err := registry.ParseKey(otherPub)
	if err != nil {
		t.Fatal(err)
	}
	f.reg.PushChart(t, chart+":1.3.0")
	f.reg.Sign(t, chart, f.reg.PushChartConfig(t, chart+":1.4.0", []byte(`{"apiVersion":"v2","name":"example-chart","version":"1.1.0"}`)), f.priv)
	f.reg.Sign(t, appRepo, f.reg.PushIndex(t, appRepo+":amd64-only", "amd64"), f.priv)

	for _, tc := range []struct {
		name string
		edit func(o *Options)
		keys []registry.Key
		want string
	}{
		{"wrong key", nil, []registry.Key{otherKey}, "image " + f.reg.Host + "/" + appRepo + ":1.2.0"},
		{"missing architecture", func(o *Options) { o.ImageTag = "amd64-only" }, nil, appRepo + ":amd64-only has no linux/arm64"},
		{"unsigned chart", func(o *Options) { o.ChartVersion = "1.3.0" }, nil, "chart " + f.reg.Host + "/" + chart + ":1.3.0"},
		{"missing chart", func(o *Options) { o.ChartVersion = "9.9.9" }, nil, chart + ":9.9.9"},
		{"chart version other than its tag", func(o *Options) { o.ChartVersion = "1.4.0" }, nil, "records version 1.1.0"},
		{"no chart version", func(o *Options) { o.ChartVersion = "" }, nil, "give --chart-version"},
		{"chart repository not oci", func(o *Options) { o.ChartRepository = "https://charts.example.com" }, nil, "must start with oci://"},
		{"bad notes", func(o *Options) { o.Notes = "```yaml ilm:changes\n- kind: x\n```\n" }, nil, "ilm:changes block"},
	} {
		opts := f.options()
		if tc.edit != nil {
			tc.edit(&opts)
		}
		_, err := f.build(t, opts, tc.keys...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestBuildRefusesACompanionImageMissingAnArchitecture(t *testing.T) {
	f := newFixture(t)
	f.reg.Sign(t, sidecar, f.reg.PushIndex(t, sidecar+":amd64-only", "amd64"), f.priv)
	editDescriptor(t, f.dir, "example-sidecar:2.0.0", "example-sidecar:amd64-only")
	_, err := f.build(t, f.options())
	if err == nil || !strings.Contains(err.Error(), sidecar+":amd64-only has no linux/arm64") {
		t.Errorf("got %v", err)
	}
}

func TestBuildRefusesPathsLeavingTheRepository(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(t.TempDir(), "outside.svg")
	if err := os.WriteFile(outside, []byte("<svg/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.dir, "icon.svg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.dir, "icon.svg")); err != nil {
		t.Fatal(err)
	}
	_, err := f.build(t, f.options())
	if err == nil || !strings.Contains(err.Error(), "inside the repository") {
		t.Errorf("got %v", err)
	}
}

func TestBuildDescriptorErrors(t *testing.T) {
	f := newFixture(t)
	for name, edit := range map[string][2]string{
		"icon type":        {"icon: icon.svg", "icon: icon.gif"},
		"icon directory":   {"icon: icon.svg", "icon: docs.svg"},
		"companion digest": {":2.0.0", "@sha256:" + strings.Repeat("a", 64)},
		"bad image":        {"image: " + f.reg.Host, "image: UPPER"},
		"not yaml":         {"apiVersion:", "\t:"},
	} {
		dir := repo(t, f.reg.Host)
		if err := os.Mkdir(filepath.Join(dir, "docs.svg"), 0o755); err != nil {
			t.Fatal(err)
		}
		editDescriptor(t, dir, edit[0], edit[1])
		opts := f.options()
		opts.Dir = dir
		if _, err := f.build(t, opts); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
	opts := f.options()
	opts.Dir = t.TempDir()
	if _, err := f.build(t, opts); err == nil {
		t.Error("a repository without connector.yaml passed")
	}
}

func TestBuildChartFromChartYAMLAndOperatorManifest(t *testing.T) {
	f := newFixture(t)
	chartDir := filepath.Join(f.dir, "deploy", "chart")
	if err := os.MkdirAll(chartDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		if err := os.WriteFile(filepath.Join(f.dir, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("deploy/chart/Chart.yaml", "apiVersion: v2\nname: example-authority-connector\nversion: 1.2.0\n")
	write("deploy/connector.yaml", "kind: Connector\n")
	editDescriptor(t, f.dir, "      chart:\n        name: example-authority-connector\n",
		"      chart:\n        path: deploy/chart\n      operator:\n        manifest: deploy/connector.yaml\n")
	editDescriptor(t, f.dir, "    kubernetes:\n", "    external:\n      artifacts:\n        - { name: agent, type: binary, os: linux, arch: amd64, url: https://downloads.example.com/agent, sha256: "+strings.Repeat("b", 64)+", signed: true }\n    kubernetes:\n")
	opts := f.options()
	opts.ChartVersion = ""
	m, err := f.build(t, opts)
	if err != nil {
		t.Fatal(err)
	}
	if m.Artifacts.Chart.Version != "1.2.0" || m.Artifacts.Chart.Digest != f.chart.String() {
		t.Errorf("chart %+v", m.Artifacts.Chart)
	}
	op := m.Artifacts.OperatorManifest
	if op.Path != "deploy/connector.yaml" || op.Content != "kind: Connector\n" || len(op.SHA256) != 64 {
		t.Errorf("operator manifest %+v", op)
	}
	if len(m.Artifacts.External) != 1 || !m.Artifacts.External[0].Signed {
		t.Errorf("external %+v", m.Artifacts.External)
	}

	write("deploy/chart/Chart.yaml", "name: [")
	if _, err := f.build(t, opts); err == nil || !strings.Contains(err.Error(), "Chart.yaml") {
		t.Errorf("broken Chart.yaml: %v", err)
	}
	write("deploy/chart/Chart.yaml", "apiVersion: v2\nname: example-authority-connector\nversion: 1.2.0\n")
	if err := os.Remove(filepath.Join(f.dir, "deploy/connector.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.build(t, opts); err == nil {
		t.Error("a missing operator manifest passed")
	}
}

func TestVersion(t *testing.T) {
	for _, tc := range []struct{ given, tag, want string }{
		{"2.0.0", "v1.0.0", "2.0.0"},
		{"", "v1.2.3", "1.2.3"},
		{"", "1.2.3-rc.1", "1.2.3-rc.1"},
	} {
		if got, err := Version(tc.given, tc.tag); err != nil || got != tc.want {
			t.Errorf("%q %q: got %q %v", tc.given, tc.tag, got, err)
		}
	}
	for _, tag := range []string{"", "release-1", "v1.2"} {
		if got, err := Version("", tag); err == nil || !strings.Contains(err.Error(), "--version") {
			t.Errorf("%q: got %q %v", tag, got, err)
		}
	}
}

func TestParseNotes(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/release/notes.md")
	if err != nil {
		t.Fatal(err)
	}
	notes, changes, err := ParseNotes(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	wantNotes := "# Example Authority Connector 1.2.0\n\n- Adds certificate renewal.\n\nSee the documentation for details."
	if notes != wantNotes {
		t.Errorf("notes %q", notes)
	}
	wantChanges := []catalog.Change{
		{Type: "breaking", Summary: "The renewal endpoint moved.", Reference: "https://git.example.com/example/example-authority-connector/issues/1"},
		{Type: "security", Summary: "Updates a vulnerable library."},
	}
	if !reflect.DeepEqual(changes, wantChanges) {
		t.Errorf("changes %+v", changes)
	}

	notes, changes, err = ParseNotes("\n \nPlain notes.\n\n")
	if notes != "Plain notes." || changes != nil || err != nil {
		t.Errorf("plain: %q %v %v", notes, changes, err)
	}
	notes, changes, err = ParseNotes("```yaml ilm:changes\n- {type: migration, summary: Run the migration.}\n```")
	if notes != "" || len(changes) != 1 || err != nil {
		t.Errorf("block only: %q %v %v", notes, changes, err)
	}
	block := "```yaml ilm:changes\n[]\n```\n"
	if _, _, err := ParseNotes(block + block); err == nil {
		t.Error("two blocks passed")
	}
	if _, _, err := ParseNotes("Notes.\n\n```yaml ilm:changes\n- {type: migration, summary: Run the migration.}\n"); err == nil || !strings.Contains(err.Error(), "closing fence") {
		t.Errorf("unclosed block: %v", err)
	}
	if _, _, err := ParseNotes(block + "Notes.\n```yaml ilm:changes\n[]\n"); err == nil {
		t.Error("an unclosed block after a closed one passed")
	}
	if _, _, err := ParseNotes("```yaml ilm:changes\n[]\n---\n- {type: migration, summary: Run the migration.}\n```\n"); err == nil || !strings.Contains(err.Error(), "exactly one YAML document") {
		t.Errorf("two documents: %v", err)
	}
}

func TestParseNotesKeepsCodeBlockIndentation(t *testing.T) {
	code := "    example-cli renew\n    example-cli status"
	for name, tc := range map[string]struct{ notes, want string }{
		"after the block":  {"Notes.\n\n```yaml ilm:changes\n[]\n```\n\n" + code + "\n", "Notes.\n\n" + code},
		"before the block": {"\n" + code + "\n\n```yaml ilm:changes\n[]\n```\n", code},
		"without a block":  {"\n\n" + code + "\n", code},
	} {
		t.Run(name, func(t *testing.T) {
			notes, _, err := ParseNotes(tc.notes)
			if err != nil || notes != tc.want {
				t.Errorf("got %q, %v", notes, err)
			}
		})
	}
}

func TestEncodeRefusesAnInvalidManifest(t *testing.T) {
	_, err := Encode(&catalog.ReleaseManifest{Kind: "ReleaseManifest"})
	if err == nil || !strings.Contains(err.Error(), "not valid") {
		t.Errorf("got %v", err)
	}
	_, err = Encode(&catalog.ReleaseManifest{Changes: []catalog.Change{{Type: "cosmetic", Summary: "x"}}})
	if err == nil || !strings.Contains(err.Error(), "/changes/0/type") {
		t.Errorf("got %v", err)
	}
}

func TestParseNotesRefusesABlockItCannotRead(t *testing.T) {
	entry := "- {type: breaking, summary: The renewal endpoint moved.}\n"
	for name, notes := range map[string]string{
		"indented fence": "Notes.\n\n  ```yaml ilm:changes\n  " + entry + "  ```\n",
		"tilde fence":    "Notes.\n\n~~~yaml ilm:changes\n" + entry + "~~~\n",
		"longer info":    "Notes.\n\n```yaml ilm:changes extra\n" + entry + "```\n",
		"two spaces":     "Notes.\n\n```yaml  ilm:changes\n" + entry + "```\n",
		"four backticks": "Notes.\n\n````yaml ilm:changes\n" + entry + "````\n",
		"in a quote":     "Notes.\n\n> ```yaml ilm:changes\n> " + entry + "> ```\n",
		"in a list item": "Notes.\n\n- ```yaml ilm:changes\n  " + entry + "  ```\n",
		"numbered item":  "Notes.\n\n1. ```yaml ilm:changes\n   " + entry + "   ```\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, changes, err := ParseNotes(notes); err == nil {
				t.Errorf("passed with changes %v", changes)
			}
		})
	}
}

func TestEncodeRefusesAManifestTheCatalogCannotHold(t *testing.T) {
	f := newFixture(t)
	m, err := f.build(t, f.options())
	if err != nil {
		t.Fatal(err)
	}
	m.ReleaseNotes = strings.Repeat("x", catalog.MaxFileSize)
	if _, err := Encode(m); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("got %v", err)
	}
}

func TestParseNotesKeepsExamplesInOtherFences(t *testing.T) {
	example := "```yaml ilm:changes\n- {type: breaking, summary: An example.}\n```\n"
	for name, notes := range map[string]string{
		"four backticks": "Write changes like this:\n\n````markdown\n" + example + "````\n",
		"tildes":         "Write changes like this:\n\n~~~markdown\n" + example + "~~~\n",
	} {
		t.Run(name, func(t *testing.T) {
			got, changes, err := ParseNotes(notes)
			if err != nil || len(changes) != 0 || got != strings.TrimSpace(notes) {
				t.Errorf("got %q %v %v", got, changes, err)
			}
		})
	}
	notes := "````markdown\n" + example + "````\n\n```yaml ilm:changes\n- {type: fixed, summary: A real fix.}\n```\n"
	got, changes, err := ParseNotes(notes)
	if err != nil || len(changes) != 1 || changes[0].Summary != "A real fix." || !strings.Contains(got, "An example.") {
		t.Errorf("got %q %v %v", got, changes, err)
	}
}

func TestParseNotesReadsFencesAsCommonMarkDoes(t *testing.T) {
	example := "```yaml ilm:changes\n- {type: breaking, summary: An example.}\n```\n"
	entry := "```yaml ilm:changes\n- {type: fixed, summary: A real fix.}\n"
	for name, closer := range map[string]string{
		"longer closing fence":   "`````",
		"indented closing fence": "   ```",
	} {
		t.Run(name, func(t *testing.T) {
			got, changes, err := ParseNotes("Notes.\n\n" + entry + closer + "\n\nMore notes.\n")
			if err != nil || len(changes) != 1 || got != "Notes.\n\nMore notes." {
				t.Errorf("got %q %v %v", got, changes, err)
			}
		})
	}
	for name, notes := range map[string]string{
		"closer indented four spaces": "```text\n    ```\n" + example,
		"closer with a backtick":      "```text\n``` `\n" + example,
		"unclosed fence":              "~~~text\n" + example,
	} {
		t.Run(name, func(t *testing.T) {
			got, changes, err := ParseNotes(notes)
			if err != nil || len(changes) != 0 || got != strings.TrimSpace(notes) {
				t.Errorf("got %q %v %v", got, changes, err)
			}
		})
	}
	block := "```yaml ilm:changes\n- {type: fixed, summary: A real fix.}\n```\n"
	for name, text := range map[string]string{
		"backtick in the info string": "```text`more",
		"inline code":                 "``` `x` ``` is inline code.",
	} {
		t.Run(name, func(t *testing.T) {
			got, changes, err := ParseNotes(text + "\n\n" + block)
			if err != nil || len(changes) != 1 || changes[0].Summary != "A real fix." || got != text {
				t.Errorf("got %q %v %v", got, changes, err)
			}
		})
	}
}

const installerURL = "https://registry.example.com/v2/example/agent/blobs/sha256:"

func installersYAML(name, sha, signed string) string {
	return "- { name: " + name + ", url: \"" + installerURL + sha + "\", sha256: " + sha + ", signed: " + signed + " }\n"
}

// buildWithInstallers builds a manifest whose descriptor declares the external
// artifacts, with the installers file content.
func buildWithInstallers(t *testing.T, declared, installers string) (*catalog.ReleaseManifest, error) {
	t.Helper()
	f := newFixture(t)
	editDescriptor(t, f.dir, "    kubernetes:\n", "    external:\n      artifacts:\n"+declared+"    kubernetes:\n")
	opts := f.options()
	var err error
	if opts.Installers, err = ParseInstallers([]byte(installers)); err != nil {
		return nil, err
	}
	m, err := f.build(t, opts)
	if err != nil {
		return nil, err
	}
	_, err = Encode(m)
	return m, err
}

func TestBuildTakesInstallersFromTheRelease(t *testing.T) {
	sha := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)
	m, err := buildWithInstallers(t,
		"        - { name: installer, type: msi }\n        - { name: agent, url: https://downloads.example.com/agent, sha256: "+other+", signed: true }\n",
		installersYAML("installer", sha, "true"))
	if err != nil {
		t.Fatal(err)
	}
	want := []catalog.ExternalArtifact{
		{Name: "installer", URL: installerURL + sha, SHA256: sha, Signed: true},
		{Name: "agent", URL: "https://downloads.example.com/agent", SHA256: other, Signed: true},
	}
	if !reflect.DeepEqual(m.Artifacts.External, want) {
		t.Errorf("external %+v, want %+v", m.Artifacts.External, want)
	}
}

func TestBuildRefusesInstallers(t *testing.T) {
	sha := strings.Repeat("a", 64)
	entry := installersYAML("installer", sha, "true")
	for _, tc := range []struct{ name, declared, installers, want string }{
		{"no value anywhere", "{ name: installer }", "[]", "/artifacts/external/0/url"},
		{"another declared url", "{ name: installer, url: https://downloads.example.com/x }", entry, "/artifacts/external/0/url"},
		{"another declared sha256", "{ name: installer, sha256: " + strings.Repeat("b", 64) + " }", entry, "/artifacts/external/0/sha256"},
		{"another declared signed", "{ name: installer, signed: false }", entry, "/artifacts/external/0/signed"},
		{"undeclared name", "{ name: agent }", entry, `declares no installer "installer"`},
		{"repeated name", "{ name: installer }", entry + entry, `more than one entry for "installer"`},
		{"missing signed", "{ name: installer }", "- { name: installer, url: https://downloads.example.com/x, sha256: " + sha + " }", "needs name, url, sha256 and signed"},
		{"unknown field", "{ name: installer }", "- { name: installer, sha512: x }", "sha512"},
		{"no list", "{ name: installer }", "null", "holds no list"},
		{"two documents", "{ name: installer }", "[]\n---\n[]\n", "installers file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildWithInstallers(t, "        - "+tc.declared+"\n", tc.installers)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestBuildRefusesInstallersWithoutExternalDeployment(t *testing.T) {
	f := newFixture(t)
	opts := f.options()
	signed := true
	opts.Installers = []Installer{{Name: "installer", URL: installerURL, SHA256: strings.Repeat("a", 64), Signed: &signed}}
	if _, err := f.build(t, opts); err == nil || !strings.Contains(err.Error(), "declares no installer") {
		t.Errorf("got %v", err)
	}
}
