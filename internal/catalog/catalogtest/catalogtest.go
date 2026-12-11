// Package catalogtest writes fixture catalogs and signs them as cosign
// sign-blob --bundle does.
package catalogtest

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
)

// Repository is the source repository of a fixture product.
func Repository(id string) string { return "https://git.example.com/example/" + id }

// Release describes a fixture release manifest; empty fields take defaults.
// KeyID defaults to the first key of the publisher record in the catalog.
type Release struct {
	Publisher, ID, Version, Name string
	Repository, Visibility       string
	Lifecycle, ReplacedBy        string
	KeyID                        string
}

// Write writes a public catalog: key catalog-2026 (keyPEM) valid from
// 2026-01-01, publisher example, example-authority-connector 1.0.0 and 1.1.0,
// and example-discovery-connector 2.0.0. It writes no index.
func Write(t *testing.T, dir string, keyPEM []byte) {
	t.Helper()
	WriteFile(t, dir, "catalog.yaml", "apiVersion: catalog.otilm.com/v1\nkind: Catalog\nname: example-catalog\nvisibility: public\n")
	WriteFile(t, dir, "keys/keys.yaml", "apiVersion: catalog.otilm.com/v1\nkind: KeyList\nkeys:\n  - id: catalog-2026\n    validFrom: \"2026-01-01T00:00:00Z\"\n")
	WriteFile(t, dir, "keys/catalog-2026.pub", string(keyPEM))
	WriteFile(t, dir, "consent.yaml", "apiVersion: catalog.otilm.com/v1\nkind: ConsentList\nentries: []\n")
	repositories := ""
	for _, id := range []string{"example-authority-connector", "example-discovery-connector", "example-internal-connector"} {
		repositories += "  - " + Repository(id) + "\n"
	}
	indented := "  - |\n    " + strings.ReplaceAll(strings.TrimSpace(string(keyPEM)), "\n", "\n    ") + "\n"
	WriteFile(t, dir, "publishers/example.yaml", "apiVersion: catalog.otilm.com/v1\nkind: Publisher\npublisher: example\nname: Example Connectors\n"+
		"repositories:\n"+repositories+"keys:\n"+indented+"support: official\napprovedBy: catalog-maintainer\napproved: \"2026-11-01T00:00:00Z\"\n")
	WriteRelease(t, dir, Release{ID: "example-authority-connector", Version: "1.0.0"})
	WriteRelease(t, dir, Release{ID: "example-authority-connector", Version: "1.1.0"})
	WriteRelease(t, dir, Release{ID: "example-discovery-connector", Version: "2.0.0"})
}

// WriteRelease writes products/<publisher>/<id>/releases/<version>.yaml from
// the valid release manifest in testdata.
func WriteRelease(t *testing.T, dir string, r Release) {
	t.Helper()
	r.Publisher = cmp.Or(r.Publisher, "example")
	r.Repository = cmp.Or(r.Repository, Repository(r.ID))
	_, file, _, _ := runtime.Caller(0)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "catalog", "valid", "release-manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["publisher"], m["id"], m["version"] = r.Publisher, r.ID, r.Version
	source := m["source"].(map[string]any)
	source["repository"], source["visibility"] = r.Repository, cmp.Or(r.Visibility, "public")
	delete(source, "tag")
	metadata := m["descriptor"].(map[string]any)["metadata"].(map[string]any)
	metadata["id"], metadata["name"], metadata["repository"] = r.ID, cmp.Or(r.Name, r.ID+" "+r.Version), r.Repository
	metadata["lifecycle"], metadata["replacedBy"] = cmp.Or(r.Lifecycle, "active"), nil
	if r.ReplacedBy != "" {
		metadata["replacedBy"] = r.ReplacedBy
	}
	if keyID := cmp.Or(r.KeyID, publisherKeyID(t, dir, r.Publisher)); keyID != "" {
		signatures := m["signatures"].(map[string]any)
		signatures["image"].(map[string]any)["keyId"] = keyID
		signatures["chart"].(map[string]any)["keyId"] = keyID
	}
	out, err := yaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	WriteFile(t, dir, fmt.Sprintf("products/%s/%s/releases/%s.yaml", r.Publisher, r.ID, r.Version), string(out))
}

// publisherKeyID returns the key id of the first key in the record of
// publisher in dir, or "" when dir has no such record.
func publisherKeyID(t *testing.T, dir, publisher string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "publishers", publisher+".yaml"))
	if err != nil {
		return ""
	}
	record, err := catalog.ParsePublisher(raw)
	if err != nil || len(record.Keys) == 0 {
		t.Fatalf("publisher record %s: %v", publisher, err)
	}
	key, err := catalog.ParsePublicKey([]byte(record.Keys[0]))
	if err != nil {
		t.Fatal(err)
	}
	id, err := catalog.KeyFingerprint(key)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Advisory describes a fixture lifecycle advisory of example/<ID>; Affects
// defaults to "*" and Revision to 1.
type Advisory struct {
	ID                    string
	Number, Revision      int
	Affects               string
	Lifecycle, ReplacedBy string
}

// WriteLifecycleAdvisory writes advisory number of example/<id> that moves
// the product to lifecycle with successor replacedBy.
func WriteLifecycleAdvisory(t *testing.T, dir, id string, number int, lifecycle, replacedBy string) {
	t.Helper()
	WriteAdvisory(t, dir, Advisory{ID: id, Number: number, Lifecycle: lifecycle, ReplacedBy: replacedBy})
}

// WriteAdvisory writes the lifecycle advisory a.
func WriteAdvisory(t *testing.T, dir string, a Advisory) {
	t.Helper()
	replacedBy := ""
	if a.ReplacedBy != "" {
		replacedBy = "  replacedBy: " + a.ReplacedBy + "\n"
	}
	WriteFile(t, dir, fmt.Sprintf("products/example/%s/advisories/%d.yaml", a.ID, a.Number), fmt.Sprintf(
		"apiVersion: catalog.otilm.com/v1\nkind: Advisory\npublisher: example\nid: %s\nnumber: %d\nrevision: %d\naffects: %q\n"+
			"action:\n  type: lifecycle\n  lifecycle: %s\n%sreason: Fixture.\nreader: [warn]\npublished: \"2026-12-01T00:00:00Z\"\n",
		a.ID, a.Number, max(a.Revision, 1), cmp.Or(a.Affects, "*"), a.Lifecycle, replacedBy))
}

// WriteFile writes content to dir/rel, creating its directories.
func WriteFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Listed returns the paths of every file index.json in dir lists.
func Listed(t *testing.T, dir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, catalog.IndexFile))
	if err != nil {
		t.Fatal(err)
	}
	index, err := catalog.ParseIndex(raw)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, k := range index.Keys {
		out = append(out, k.Path)
	}
	for _, p := range index.Publishers {
		out = append(out, p.Path)
	}
	for _, p := range index.Products {
		for _, r := range p.Releases {
			out = append(out, r.Path)
		}
		for _, a := range p.Advisories {
			out = append(out, a.Path)
		}
	}
	return out
}

// Sign writes a bundle by key for every listed file and for index.json.
func Sign(t *testing.T, dir string, key *ecdsa.PrivateKey) {
	t.Helper()
	for _, rel := range append(Listed(t, dir), catalog.IndexFile) {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		WriteFile(t, dir, rel+catalog.BundleSuffix, string(Bundle(t, key, data)))
	}
}

// Bundle returns a Sigstore bundle v0.3 with a message signature by key over
// data, shaped as cosign v3 sign-blob writes it without a transparency log.
func Bundle(t *testing.T, key *ecdsa.PrivateKey, data []byte) []byte {
	t.Helper()
	sum := sha256.Sum256(data)
	sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(map[string]any{
		"mediaType":            "application/vnd.dev.sigstore.bundle.v0.3+json",
		"verificationMaterial": map[string]any{"publicKey": map[string]string{"hint": "fixture"}},
		"messageSignature": map[string]any{
			"messageDigest": map[string]any{"algorithm": "SHA2_256", "digest": sum[:]},
			"signature":     sig,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
