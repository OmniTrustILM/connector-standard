package catalog_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/catalog/catalogtest"
	"github.com/OmniTrustILM/connector-standard/internal/registry/registrytest"
)

const otherKeyID = "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"

func newCatalog(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	_, pub := registrytest.NewKey(t)
	catalogtest.Write(t, dir, pub)
	return dir
}

// writeIndex builds the index of dir, writes it and returns it.
func writeIndex(t *testing.T, dir string) *catalog.Index {
	t.Helper()
	out, _, err := catalog.BuildIndex(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, catalog.IndexFile), out, 0o644); err != nil {
		t.Fatal(err)
	}
	index, err := catalog.ParseIndex(out)
	if err != nil {
		t.Fatal(err)
	}
	return index
}

// buildTwice builds the index of dir twice and returns it once both builds
// match and the index is valid.
func buildTwice(t *testing.T, dir string) []byte {
	t.Helper()
	first, changed, err := catalog.BuildIndex(dir, nil)
	if err != nil || !changed {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	second, _, err := catalog.BuildIndex(dir, nil)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("second build differs (err %v)", err)
	}
	if violations, err := catalog.ValidateIndex(first); err != nil || len(violations) > 0 {
		t.Fatalf("index is invalid: %v %v", violations, err)
	}
	return first
}

func TestBuildIndexIsDeterministic(t *testing.T) {
	dir := newCatalog(t)
	first := buildTwice(t, dir)
	index := writeIndex(t, dir)
	if index.Serial != 1 || index.Catalog != "example-catalog" || index.Visibility != "public" {
		t.Errorf("index header %+v", index)
	}
	if len(index.Products) != 2 || index.Products[0].ID != "example-authority-connector" || index.Products[1].ID != "example-discovery-connector" {
		t.Fatalf("products %+v", index.Products)
	}
	p := index.Products[0]
	if p.Name != "example-authority-connector 1.1.0" || p.Support != "official" || p.Lifecycle != "active" || len(p.Releases) != 2 || p.Releases[1].Version != "1.1.0" {
		t.Errorf("product %+v", p)
	}
	if len(index.Keys) != 1 || index.Keys[0].Path != "keys/catalog-2026.pub" || len(index.Publishers) != 1 {
		t.Errorf("keys %+v publishers %+v", index.Keys, index.Publishers)
	}
	if !strings.HasSuffix(string(first), "}\n") || !strings.Contains(string(first), "\n  \"serial\": 1,\n") {
		t.Errorf("formatting:\n%s", first)
	}
}

func TestBuildIndexSerial(t *testing.T) {
	dir := newCatalog(t)
	writeIndex(t, dir)
	out, changed, err := catalog.BuildIndex(dir, nil)
	if err != nil || changed {
		t.Fatalf("unchanged catalog: changed %v, err %v", changed, err)
	}
	if index, _ := catalog.ParseIndex(out); index.Serial != 1 {
		t.Errorf("serial %d, want 1", index.Serial)
	}
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0"})
	_, changed, err = catalog.BuildIndex(dir, nil)
	if err != nil || !changed {
		t.Fatalf("changed catalog: changed %v, err %v", changed, err)
	}
	if index := writeIndex(t, dir); index.Serial != 2 {
		t.Errorf("serial %d, want 2", index.Serial)
	}
	if index := writeIndex(t, dir); index.Serial != 2 {
		t.Errorf("serial %d after an unchanged rebuild, want 2", index.Serial)
	}
}

func TestBuildIndexRefusesUnreadableIndex(t *testing.T) {
	dir := newCatalog(t)
	catalogtest.WriteFile(t, dir, catalog.IndexFile, "{")
	if _, _, err := catalog.BuildIndex(dir, nil); err == nil || !strings.Contains(err.Error(), "index.json") {
		t.Errorf("got %v", err)
	}
}

func TestBuildIndexLifecycleAndTombstone(t *testing.T) {
	dir := newCatalog(t)
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-discovery-connector", Version: "2.1.0", Lifecycle: "deprecated", ReplacedBy: "example-next-connector"})
	catalogtest.WriteLifecycleAdvisory(t, dir, "example-authority-connector", 1, "deprecated", "example-other-connector")
	catalogtest.WriteLifecycleAdvisory(t, dir, "example-authority-connector", 2, "retired", "example-discovery-connector")
	index := writeIndex(t, dir)
	retired, deprecated := index.Products[0], index.Products[1]
	if retired.Lifecycle != "retired" || !retired.Tombstone || retired.ReplacedBy != "example-discovery-connector" || len(retired.Releases) != 2 || len(retired.Advisories) != 2 || retired.Advisories[1].Number != 2 {
		t.Errorf("retired product %+v", retired)
	}
	if deprecated.Lifecycle != "deprecated" || deprecated.Tombstone || deprecated.ReplacedBy != "example-next-connector" {
		t.Errorf("deprecated product %+v", deprecated)
	}
}

func TestBuildIndexLifecycleAdvisoryWithoutSuccessorClearsReplacedBy(t *testing.T) {
	dir := newCatalog(t)
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-discovery-connector", Version: "2.1.0", Lifecycle: "deprecated", ReplacedBy: "example-next-connector"})
	catalogtest.WriteLifecycleAdvisory(t, dir, "example-discovery-connector", 1, "deprecated", "example-other-connector")
	catalogtest.WriteLifecycleAdvisory(t, dir, "example-discovery-connector", 2, "active", "")
	if p := writeIndex(t, dir).Products[1]; p.Lifecycle != "active" || p.ReplacedBy != "" {
		t.Errorf("product %+v", p)
	}
}

func TestBuildIndexLifecycleAdvisoryAffectsANewestPreRelease(t *testing.T) {
	dir := newCatalog(t)
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "2.0.0-rc.1"})
	catalogtest.WriteAdvisory(t, dir, catalogtest.Advisory{ID: "example-authority-connector", Number: 1, Affects: ">=1.0.0", Lifecycle: "retired", ReplacedBy: "example-discovery-connector"})
	if p := writeIndex(t, dir).Products[0]; !p.Tombstone {
		t.Errorf("an advisory for >=1.0.0 did not retire a product whose newest release is 2.0.0-rc.1: %+v", p)
	}
}

func TestBuildIndexLifecycleAdvisoryAffectsNewestRelease(t *testing.T) {
	dir := newCatalog(t)
	catalogtest.WriteAdvisory(t, dir, catalogtest.Advisory{ID: "example-authority-connector", Number: 1, Affects: "1.0.0", Lifecycle: "retired", ReplacedBy: "example-discovery-connector"})
	p := writeIndex(t, dir).Products[0]
	if p.Lifecycle != "active" || p.Tombstone || p.ReplacedBy != "" {
		t.Errorf("an advisory for 1.0.0 changed the product: %+v", p)
	}
	catalogtest.WriteAdvisory(t, dir, catalogtest.Advisory{ID: "example-authority-connector", Number: 2, Affects: ">=1.1.0", Lifecycle: "deprecated", ReplacedBy: "example-discovery-connector"})
	if p := writeIndex(t, dir).Products[0]; p.Lifecycle != "deprecated" || p.ReplacedBy != "example-discovery-connector" {
		t.Errorf("an advisory for the newest release did not change the product: %+v", p)
	}
}

func TestBuildIndexBase(t *testing.T) {
	dir := newCatalog(t)
	catalogtest.WriteAdvisory(t, dir, catalogtest.Advisory{ID: "example-authority-connector", Number: 1, Revision: 2, Lifecycle: "active"})
	writeIndex(t, dir)
	base, err := os.ReadFile(filepath.Join(dir, catalog.IndexFile))
	if err != nil {
		t.Fatal(err)
	}
	catalogtest.WriteFile(t, dir, catalog.IndexFile, strings.Replace(string(base), `"serial": 1`, `"serial": 9`, 1))
	out, changed, err := catalog.BuildIndex(dir, base)
	if err != nil || !changed || !bytes.Equal(out, base) {
		t.Fatalf("unchanged against the base: changed %v, err %v\n%s", changed, err, out)
	}
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0"})
	out, _, err = catalog.BuildIndex(dir, base)
	if index, _ := catalog.ParseIndex(out); err != nil || index.Serial != 2 {
		t.Fatalf("new release: index %s, err %v", out, err)
	}

	cases := map[string]struct {
		edit func(t *testing.T, dir string)
		want string
	}{
		"changed release": {func(t *testing.T, dir string) {
			catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.0.0", Name: "Changed"})
		}, "products/example/example-authority-connector/releases/1.0.0.yaml: changed since the base index"},
		"removed release": {func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "products/example/example-discovery-connector/releases/2.0.0.yaml")); err != nil {
				t.Fatal(err)
			}
		}, "products/example/example-discovery-connector/releases/2.0.0.yaml: removed since the base index"},
		"lower advisory revision": {func(t *testing.T, dir string) {
			catalogtest.WriteAdvisory(t, dir, catalogtest.Advisory{ID: "example-authority-connector", Number: 1, Revision: 1, Lifecycle: "active"})
		}, "products/example/example-authority-connector/advisories/1.yaml: revision 1 is lower than revision 2 in the base index"},
		"advisory changed without a new revision": {func(t *testing.T, dir string) {
			catalogtest.WriteAdvisory(t, dir, catalogtest.Advisory{ID: "example-authority-connector", Number: 1, Revision: 2, Lifecycle: "deprecated"})
		}, "products/example/example-authority-connector/advisories/1.yaml: changed without a new revision since the base index"},
		"removed advisory": {func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "products/example/example-authority-connector/advisories/1.yaml")); err != nil {
				t.Fatal(err)
			}
		}, "products/example/example-authority-connector/advisories/1.yaml: removed since the base index"},
		"catalog visibility changed": {func(t *testing.T, dir string) {
			replaceInFile(t, dir, "catalog.yaml", "visibility: public\n", "visibility: private\n")
		}, "catalog.yaml: visibility private differs from public in the base index"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			edited := t.TempDir()
			if err := os.CopyFS(edited, os.DirFS(dir)); err != nil {
				t.Fatal(err)
			}
			tc.edit(t, edited)
			if _, _, err := catalog.BuildIndex(edited, base); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestBuildIndexRefusesAnInvalidBase(t *testing.T) {
	for _, base := range []string{"null", "{}"} {
		t.Run(base, func(t *testing.T) {
			dir := newCatalog(t)
			if _, _, err := catalog.BuildIndex(dir, []byte(base)); err == nil || !strings.Contains(err.Error(), "base index.json") {
				t.Errorf("--base: got %v", err)
			}
			catalogtest.WriteFile(t, dir, catalog.IndexFile, base)
			if _, _, err := catalog.BuildIndex(dir, nil); err == nil || !strings.Contains(err.Error(), "base index.json") {
				t.Errorf("index.json: got %v", err)
			}
		})
	}
}

func TestBuildIndexComparesCanonicalRepositoryURLs(t *testing.T) {
	internal := catalogtest.Release{ID: "example-internal-connector", Version: "1.0.0", Visibility: "internal", Repository: catalogtest.Repository("example-internal-connector") + ".git"}
	dir := newCatalog(t)
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0", Repository: catalogtest.Repository("example-authority-connector") + ".git"})
	catalogtest.WriteRelease(t, dir, internal)
	catalogtest.WriteFile(t, dir, "consent.yaml", "apiVersion: catalog.otilm.com/v1\nkind: ConsentList\nentries:\n"+
		"  - repository: "+catalogtest.Repository(internal.ID)+"/\n    approvedBy: catalog-maintainer\n    date: \"2026-12-01T00:00:00Z\"\n")
	if _, _, err := catalog.BuildIndex(dir, nil); err != nil {
		t.Errorf("got %v", err)
	}
}

func TestBuildIndexConsent(t *testing.T) {
	internal := catalogtest.Release{ID: "example-internal-connector", Version: "1.0.0", Visibility: "internal"}
	dir := newCatalog(t)
	catalogtest.WriteRelease(t, dir, internal)
	if _, _, err := catalog.BuildIndex(dir, nil); err == nil || !strings.Contains(err.Error(), "is internal and has no entry in consent.yaml") {
		t.Errorf("without consent: %v", err)
	}
	catalogtest.WriteFile(t, dir, "consent.yaml", "apiVersion: catalog.otilm.com/v1\nkind: ConsentList\nentries:\n"+
		"  - repository: "+catalogtest.Repository(internal.ID)+"\n    approvedBy: catalog-maintainer\n    date: \"2026-12-01T00:00:00Z\"\n")
	if _, _, err := catalog.BuildIndex(dir, nil); err != nil {
		t.Errorf("with consent: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "consent.yaml")); err != nil {
		t.Fatal(err)
	}
	catalogtest.WriteFile(t, dir, "catalog.yaml", "apiVersion: catalog.otilm.com/v1\nkind: Catalog\nname: example-private\nvisibility: private\n")
	if _, _, err := catalog.BuildIndex(dir, nil); err != nil {
		t.Errorf("private catalog: %v", err)
	}
}

func TestBuildIndexRefuses(t *testing.T) {
	cases := map[string]struct {
		edit func(t *testing.T, dir string)
		want string
	}{
		"repository not listed for the publisher": {func(t *testing.T, dir string) {
			catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0", Repository: "https://git.example.com/other/example-authority-connector"})
		}, "releases/1.2.0.yaml: repository https://git.example.com/other/example-authority-connector is not listed for publisher example"},
		"publisher without a record": {func(t *testing.T, dir string) {
			catalogtest.WriteRelease(t, dir, catalogtest.Release{Publisher: "other", ID: "example-authority-connector", Version: "1.0.0"})
		}, "publisher other has no record"},
		"version does not match the path": {func(t *testing.T, dir string) {
			copyFile(t, dir, "products/example/example-authority-connector/releases/1.0.0.yaml", "products/example/example-authority-connector/releases/1.0.1.yaml")
		}, "releases/1.0.1.yaml: the manifest is example/example-authority-connector 1.0.0, which does not match its path"},
		"invalid manifest": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "products/example/example-authority-connector/releases/1.0.0.yaml", "apiVersion: catalog.otilm.com/v1\nkind: ReleaseManifest\n")
		}, "releases/1.0.0.yaml: /publisher: missing property publisher"},
		"unparsable manifest": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "products/example/example-authority-connector/releases/1.0.0.yaml", "{")
		}, "releases/1.0.0.yaml:"},
		"file in the wrong place": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "products/example/example-authority-connector/notes.yaml", "x: 1\n")
		}, "notes.yaml: not a release manifest or advisory"},
		"unknown product directory": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "products/example/example-authority-connector/drafts/1.yaml", "x: 1\n")
		}, "drafts is neither releases nor advisories"},
		"symlink under products": {func(t *testing.T, dir string) {
			if err := os.Symlink("1.0.0.yaml", filepath.Join(dir, "products/example/example-authority-connector/releases/2.0.0.yaml")); err != nil {
				t.Fatal(err)
			}
		}, "releases/2.0.0.yaml: not a regular file"},
		"advisory without a release": {func(t *testing.T, dir string) {
			catalogtest.WriteLifecycleAdvisory(t, dir, "example-unknown-connector", 1, "retired", "example-authority-connector")
		}, "products/example/example-unknown-connector: advisories without a release"},
		"advisory number does not match the path": {func(t *testing.T, dir string) {
			catalogtest.WriteLifecycleAdvisory(t, dir, "example-authority-connector", 1, "retired", "example-discovery-connector")
			copyFile(t, dir, "products/example/example-authority-connector/advisories/1.yaml", "products/example/example-authority-connector/advisories/3.yaml")
		}, "advisories/3.yaml: the advisory is example/example-authority-connector number 1"},
		"publisher record in the wrong file": {func(t *testing.T, dir string) {
			copyFile(t, dir, "publishers/example.yaml", "publishers/other.yaml")
		}, "publishers/other.yaml: publisher example must be in publishers/example.yaml"},
		"directory under publishers": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "publishers/nested/example.yaml", "x: 1\n")
		}, "publishers/nested: unexpected directory"},
		"key listed twice": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "keys/keys.yaml", "apiVersion: catalog.otilm.com/v1\nkind: KeyList\nkeys:\n"+
				"  - { id: catalog-2026, validFrom: \"2026-01-01T00:00:00Z\" }\n  - { id: catalog-2026, validFrom: \"2026-02-01T00:00:00Z\" }\n")
		}, "keys/keys.yaml: key catalog-2026 is listed twice"},
		"key without its file": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "keys/keys.yaml", "apiVersion: catalog.otilm.com/v1\nkind: KeyList\nkeys:\n  - { id: catalog-2027, validFrom: \"2027-01-01T00:00:00Z\" }\n")
		}, "keys/catalog-2027.pub:"},
		"the same key under two ids": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "keys/keys.yaml", "apiVersion: catalog.otilm.com/v1\nkind: KeyList\nkeys:\n"+
				"  - { id: catalog-2026, validFrom: \"2026-01-01T00:00:00Z\" }\n  - { id: catalog-2027, validFrom: \"2027-01-01T00:00:00Z\" }\n")
			copyFile(t, dir, "keys/catalog-2026.pub", "keys/catalog-2027.pub")
		}, "keys/catalog-2027.pub: the same key as catalog-2026"},
		"artifact signed with a key the publisher does not list": {func(t *testing.T, dir string) {
			catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0", KeyID: otherKeyID})
		}, "releases/1.2.0.yaml: /signatures/image/keyId: " + otherKeyID + " is not a key of publisher example"},
		"file in keys/ that keys.yaml does not list": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "keys/catalog-2027.pub", "not a key\n")
		}, "keys/catalog-2027.pub: not listed in keys/keys.yaml"},
		"release bundle without its release": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "products/example/example-authority-connector/releases/9.9.9.yaml.sigstore.json", "{}\n")
		}, "releases/9.9.9.yaml.sigstore.json: a signature bundle without its file"},
		"bundle that is not a regular file": {func(t *testing.T, dir string) {
			if err := os.Symlink("1.0.0.yaml.sigstore.json", filepath.Join(dir, "products/example/example-authority-connector/releases/1.1.0.yaml.sigstore.json")); err != nil {
				t.Fatal(err)
			}
		}, "releases/1.1.0.yaml.sigstore.json: not a regular file"},
		"bundle of a bundle": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "products/example/example-authority-connector/releases/1.0.0.yaml.sigstore.json", "{}\n")
			catalogtest.WriteFile(t, dir, "products/example/example-authority-connector/releases/1.0.0.yaml.sigstore.json.sigstore.json", "{}\n")
		}, "releases/1.0.0.yaml.sigstore.json.sigstore.json: a signature bundle without its file"},
		"bundle of a directory": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "products/example/example-authority-connector/releases.sigstore.json", "{}\n")
		}, "example-authority-connector/releases.sigstore.json: a signature bundle without its file"},
		"publisher bundle without its publisher": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "publishers/other.yaml.sigstore.json", "{}\n")
		}, "publishers/other.yaml.sigstore.json: a signature bundle without its file"},
		"directory under keys": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "keys/old/catalog-2026.pub", "not a key\n")
		}, "keys/old/catalog-2026.pub: not listed in keys/keys.yaml"},
		"key file that is not a key": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "keys/catalog-2026.pub", "not a key\n")
		}, "keys/catalog-2026.pub: not a PEM public key"},
		"publisher record of another kind": {func(t *testing.T, dir string) {
			replaceInFile(t, dir, "publishers/example.yaml", "kind: Publisher\n", "kind: Advisory\n")
		}, "publishers/example.yaml: /kind:"},
		"manifest of another apiVersion": {func(t *testing.T, dir string) {
			replaceInFile(t, dir, "products/example/example-authority-connector/releases/1.0.0.yaml", "apiVersion: catalog.otilm.com/v1\n", "apiVersion: catalog.otilm.com/v2\n")
		}, "releases/1.0.0.yaml: /apiVersion:"},
		"invalid catalog.yaml": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "catalog.yaml", "apiVersion: catalog.otilm.com/v1\nkind: Catalog\nname: Example\nvisibility: public\n")
		}, "catalog.yaml: /name:"},
		"invalid consent.yaml": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "consent.yaml", "apiVersion: catalog.otilm.com/v1\nkind: ConsentList\n")
		}, "consent.yaml: /entries: missing property entries"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := newCatalog(t)
			tc.edit(t, dir)
			_, _, err := catalog.BuildIndex(dir, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func replaceInFile(t *testing.T, dir, rel, from, to string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	catalogtest.WriteFile(t, dir, rel, strings.Replace(string(raw), from, to, 1))
}

func TestBuildIndexMissingDir(t *testing.T) {
	if _, _, err := catalog.BuildIndex(filepath.Join(t.TempDir(), "missing"), nil); err == nil {
		t.Error("no error for a missing directory")
	}
}

func copyFile(t *testing.T, dir, from, to string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, from))
	if err != nil {
		t.Fatal(err)
	}
	catalogtest.WriteFile(t, dir, to, string(raw))
}

// writePublisher writes the record of publisher example with keyPEM as its
// key, repositories as its source repositories and retired appended as YAML.
func writePublisher(t *testing.T, dir string, keyPEM []byte, repositories []string, retired string) {
	t.Helper()
	listed := ""
	for _, r := range repositories {
		listed += "  - " + r + "\n"
	}
	indented := "  - |\n    " + strings.ReplaceAll(strings.TrimSpace(string(keyPEM)), "\n", "\n    ") + "\n"
	catalogtest.WriteFile(t, dir, "publishers/example.yaml", "apiVersion: catalog.otilm.com/v1\nkind: Publisher\npublisher: example\nname: Example Connectors\n"+
		"repositories:\n"+listed+"keys:\n"+indented+retired+"support: official\napprovedBy: catalog-maintainer\napproved: \"2026-11-01T00:00:00Z\"\n")
}

func fingerprint(t *testing.T, keyPEM []byte) string {
	t.Helper()
	key, err := catalog.ParsePublicKey(keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	id, err := catalog.KeyFingerprint(key)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestBuildIndexRetiredKeysAndRepositories(t *testing.T) {
	dir := t.TempDir()
	_, oldKey := registrytest.NewKey(t)
	catalogtest.Write(t, dir, oldKey)
	writeIndex(t, dir)
	base, err := os.ReadFile(filepath.Join(dir, catalog.IndexFile))
	if err != nil {
		t.Fatal(err)
	}
	oldID := fingerprint(t, oldKey)
	_, newKey := registrytest.NewKey(t)
	discovery := catalogtest.Repository("example-discovery-connector")
	authority := catalogtest.Repository("example-authority-connector")

	writePublisher(t, dir, newKey, []string{discovery}, "")
	if _, _, err := catalog.BuildIndex(dir, base); err == nil || !strings.Contains(err.Error(), oldID+" is not a key of publisher example") {
		t.Fatalf("without retirement: %v", err)
	}
	retired := "retiredRepositories:\n  - repository: " + authority + ".git\n    retired: \"2026-12-01T00:00:00Z\"\n" +
		"retiredKeys:\n  - id: " + oldID + "\n    retired: \"2026-12-01T00:00:00Z\"\n"
	writePublisher(t, dir, newKey, []string{discovery}, retired)
	if _, _, err := catalog.BuildIndex(dir, base); err != nil {
		t.Fatalf("listed releases of a retired key and repository: %v", err)
	}

	cases := map[string]struct {
		release catalogtest.Release
		want    string
	}{
		"new release signed by a retired key": {
			catalogtest.Release{ID: "example-discovery-connector", Version: "2.1.0", KeyID: oldID},
			"releases/2.1.0.yaml: /signatures/image/keyId: " + oldID + " is a retired key of publisher example",
		},
		"new release from a retired repository": {
			catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0", KeyID: fingerprint(t, newKey)},
			"releases/1.2.0.yaml: repository " + authority + " is retired for publisher example",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			edited := t.TempDir()
			if err := os.CopyFS(edited, os.DirFS(dir)); err != nil {
				t.Fatal(err)
			}
			catalogtest.WriteRelease(t, edited, tc.release)
			if _, _, err := catalog.BuildIndex(edited, base); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}
