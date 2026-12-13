package catalog_test

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/catalog/catalogtest"
	"github.com/OmniTrustILM/connector-standard/internal/registry/registrytest"
)

var now = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

const releasePath = "products/example/example-authority-connector/releases/1.0.0.yaml"

// signedCatalog writes the fixture catalog with keys.yaml replaced by keyList
// when given, indexes it and signs it.
func signedCatalog(t *testing.T, keyList string) (string, *ecdsa.PrivateKey) {
	t.Helper()
	dir := t.TempDir()
	key, pub := registrytest.NewKey(t)
	catalogtest.Write(t, dir, pub)
	if keyList != "" {
		catalogtest.WriteFile(t, dir, "keys/keys.yaml", "apiVersion: catalog.otilm.com/v1\nkind: KeyList\nkeys:\n  - "+keyList+"\n")
	}
	catalogtest.WriteLifecycleAdvisory(t, dir, "example-authority-connector", 1, "deprecated", "example-discovery-connector")
	writeIndex(t, dir)
	catalogtest.Sign(t, dir, key)
	return dir, key
}

func verify(dir string, keys ...*ecdsa.PrivateKey) error {
	var trusted []*ecdsa.PublicKey
	for _, k := range keys {
		trusted = append(trusted, &k.PublicKey)
	}
	_, err := catalog.Verify(dir, trusted, now)
	return err
}

func TestVerifyPasses(t *testing.T) {
	dir, key := signedCatalog(t, "")
	other, _ := registrytest.NewKey(t)
	index, err := catalog.Verify(dir, []*ecdsa.PublicKey{&other.PublicKey, &key.PublicKey}, now)
	if err != nil || index.Serial != 1 {
		t.Fatalf("index %+v, err %v", index, err)
	}
}

func TestVerifyRefuses(t *testing.T) {
	cases := map[string]struct {
		edit func(t *testing.T, dir string)
		want string
	}{
		"tampered manifest": {func(t *testing.T, dir string) {
			path := filepath.Join(dir, releasePath)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			raw[len(raw)-2] ^= 1
			if err := os.WriteFile(path, raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}, releasePath + ": sha256 is"},
		"unlisted release": {func(t *testing.T, dir string) {
			copyFile(t, dir, releasePath, "products/example/example-authority-connector/releases/9.0.0.yaml")
		}, "releases/9.0.0.yaml: not listed in index.json"},
		"unlisted bundle": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, "publishers/other.yaml.sigstore.json", "{}")
		}, "publishers/other.yaml.sigstore.json: not listed in index.json"},
		"unlisted key": {func(t *testing.T, dir string) {
			copyFile(t, dir, "keys/catalog-2026.pub", "keys/catalog-2027.pub")
		}, "keys/catalog-2027.pub: not listed in index.json"},
		"symlink": {func(t *testing.T, dir string) {
			if err := os.Symlink("example.yaml", filepath.Join(dir, "publishers", "link.yaml")); err != nil {
				t.Fatal(err)
			}
		}, "publishers/link.yaml: not a regular file"},
		"missing listed file": {func(t *testing.T, dir string) {
			remove(t, dir, releasePath)
		}, releasePath + ":"},
		"missing bundle": {func(t *testing.T, dir string) {
			remove(t, dir, releasePath+catalog.BundleSuffix)
		}, releasePath + ": signature bundle:"},
		"bundle of another file": {func(t *testing.T, dir string) {
			copyFile(t, dir, "publishers/example.yaml.sigstore.json", releasePath+catalog.BundleSuffix)
		}, releasePath + ": the signature does not verify with any key listed in the index"},
		"bundle that is not JSON": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, releasePath+catalog.BundleSuffix, "{")
		}, releasePath + ": the signature does not verify"},
		"bundle without a message signature": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, releasePath+catalog.BundleSuffix, `{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json"}`)
		}, releasePath + ": the signature does not verify"},
		"file signed with a key the index does not list": {func(t *testing.T, dir string) {
			other, _ := registrytest.NewKey(t)
			raw, err := os.ReadFile(filepath.Join(dir, releasePath))
			if err != nil {
				t.Fatal(err)
			}
			catalogtest.WriteFile(t, dir, releasePath+catalog.BundleSuffix, string(catalogtest.Bundle(t, other, raw)))
		}, releasePath + ": the signature does not verify with any key listed in the index"},
		"bundle with a message signature and a DSSE envelope": {func(t *testing.T, dir string) {
			raw, err := os.ReadFile(filepath.Join(dir, releasePath+catalog.BundleSuffix))
			if err != nil {
				t.Fatal(err)
			}
			catalogtest.WriteFile(t, dir, releasePath+catalog.BundleSuffix, strings.Replace(string(raw), "{", `{"dsseEnvelope":{},`, 1))
		}, releasePath + ": the signature does not verify"},
		"oversized listed file": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, releasePath, strings.Repeat("x", catalog.MaxFileSize+1))
		}, releasePath + ": larger than"},
		"invalid index": {func(t *testing.T, dir string) {
			catalogtest.WriteFile(t, dir, catalog.IndexFile, `{"apiVersion":"catalog.otilm.com/v1","kind":"CatalogIndex"}`)
		}, "index.json: /catalog: missing property catalog"},
		"missing index": {func(t *testing.T, dir string) {
			remove(t, dir, catalog.IndexFile)
		}, "index.json:"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir, key := signedCatalog(t, "")
			tc.edit(t, dir)
			if err := verify(dir, key); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func remove(t *testing.T, dir, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, rel)); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyKeyValidity(t *testing.T) {
	cases := map[string]struct{ key, want string }{
		"revoked":           {`{ id: catalog-2026, validFrom: "2026-01-01T00:00:00Z", revoked: { date: "2026-12-01T00:00:00Z", reason: Key leaked. } }`, "which was revoked on 2026-12-01T00:00:00Z: Key leaked."},
		"expired":           {`{ id: catalog-2026, validFrom: "2026-01-01T00:00:00Z", validUntil: "2026-12-01T00:00:00Z" }`, "which expired at 2026-12-01T00:00:00Z"},
		"not yet valid":     {`{ id: catalog-2026, validFrom: "2027-01-01T00:00:00Z" }`, "which is not valid before 2027-01-01T00:00:00Z"},
		"valid until later": {`{ id: catalog-2026, validFrom: "2026-01-01T00:00:00Z", validUntil: "2027-01-01T00:00:00Z" }`, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir, key := signedCatalog(t, tc.key)
			err := verify(dir, key)
			if tc.want == "" {
				if err != nil {
					t.Errorf("got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "index.json: signed with key catalog-2026, "+tc.want) || !strings.Contains(err.Error(), releasePath+": signed with key catalog-2026, "+tc.want) {
				t.Errorf("got %v, want %q for the index and every file", err, tc.want)
			}
		})
	}
}

func TestVerifyIndexSignedWithKeyNotListed(t *testing.T) {
	dir, key := signedCatalog(t, "")
	_, otherPub := registrytest.NewKey(t)
	catalogtest.WriteFile(t, dir, "keys/catalog-2026.pub", string(otherPub))
	editIndex(t, dir, key, func(index *catalog.Index) { index.Keys[0].SHA256 = sha256File(t, dir, "keys/catalog-2026.pub") })
	err := verify(dir, key)
	if err == nil || !strings.Contains(err.Error(), "index.json: the signature does not verify with any key listed in the index (the index must be signed with a --key it lists)") {
		t.Errorf("got %v", err)
	}
}

// editIndex applies edit to the index of dir and signs the catalog again.
func editIndex(t *testing.T, dir string, key *ecdsa.PrivateKey, edit func(index *catalog.Index)) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, catalog.IndexFile))
	if err != nil {
		t.Fatal(err)
	}
	index, err := catalog.ParseIndex(raw)
	if err != nil {
		t.Fatal(err)
	}
	edit(index)
	out, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	catalogtest.WriteFile(t, dir, catalog.IndexFile, string(out))
	catalogtest.Sign(t, dir, key)
}

func sha256File(t *testing.T, dir, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestVerifyChecksRecordsAgainstTheirIndexEntries(t *testing.T) {
	const otherPath = "products/example/example-discovery-connector/releases/2.0.0.yaml"
	const advisoryPath = "products/example/example-authority-connector/advisories/1.yaml"
	const publisherPath = "publishers/example.yaml"
	const otherPublisherPath = "publishers/other.yaml"
	cases := map[string]struct {
		edit func(t *testing.T, dir string, index *catalog.Index)
		want string
	}{
		"release entry pointing at another product": {func(t *testing.T, dir string, index *catalog.Index) {
			index.Products[0].Releases[0].Path, index.Products[0].Releases[0].SHA256 = otherPath, sha256File(t, dir, otherPath)
		}, otherPath + ": example/example-authority-connector 1.0.0 belongs at " + releasePath},
		"release file holding another product": {func(t *testing.T, dir string, index *catalog.Index) {
			copyFile(t, dir, otherPath, releasePath)
			index.Products[0].Releases[0].SHA256 = sha256File(t, dir, releasePath)
		}, releasePath + ": the file is example/example-discovery-connector 2.0.0, the index lists example/example-authority-connector 1.0.0"},
		"advisory with another revision": {func(t *testing.T, dir string, index *catalog.Index) {
			index.Products[0].Advisories[0].Revision = 2
		}, advisoryPath + ": the file is example/example-authority-connector number 1 revision 1, the index lists example/example-authority-connector number 1 revision 2"},
		"publisher entry pointing at another publisher's file": {func(t *testing.T, dir string, index *catalog.Index) {
			writeOtherPublisher(t, dir, otherPublisherPath)
			index.Publishers[0].Path, index.Publishers[0].SHA256 = otherPublisherPath, sha256File(t, dir, otherPublisherPath)
		}, otherPublisherPath + ": publisher example belongs at " + publisherPath},
		"publisher file holding another publisher": {func(t *testing.T, dir string, index *catalog.Index) {
			writeOtherPublisher(t, dir, publisherPath)
			index.Publishers[0].SHA256 = sha256File(t, dir, publisherPath)
		}, publisherPath + ": the file is publisher other, the index lists publisher example"},
		"product support other than its publisher record": {func(t *testing.T, dir string, index *catalog.Index) {
			index.Products[0].Support = "community"
		}, "index.json: product example/example-authority-connector has support community, publisher example has official"},
		"product without a publisher record": {func(t *testing.T, dir string, index *catalog.Index) {
			index.Publishers = nil
			remove(t, dir, publisherPath)
			remove(t, dir, publisherPath+catalog.BundleSuffix)
		}, "index.json: product example/example-authority-connector has no publisher record"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir, key := signedCatalog(t, "")
			editIndex(t, dir, key, func(index *catalog.Index) { tc.edit(t, dir, index) })
			if err := verify(dir, key); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// writeOtherPublisher writes the record of publisher example renamed to other
// at rel.
func writeOtherPublisher(t *testing.T, dir, rel string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "publishers/example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	catalogtest.WriteFile(t, dir, rel, strings.Replace(string(raw), "publisher: example\n", "publisher: other\n", 1))
}

func TestVerifyRefusesRecordsOfAnotherKindOrAPIVersion(t *testing.T) {
	const advisoryPath = "products/example/example-authority-connector/advisories/1.yaml"
	const publisherPath = "publishers/example.yaml"
	cases := map[string]struct {
		rel, old, new string
		sum           func(index *catalog.Index) *string
		want          string
	}{
		"publisher of another kind": {publisherPath, "kind: Publisher\n", "kind: Advisory\n",
			func(index *catalog.Index) *string { return &index.Publishers[0].SHA256 },
			"the file is a catalog.otilm.com/v1 Advisory, not a catalog.otilm.com/v1 Publisher"},
		"release of another apiVersion": {releasePath, "apiVersion: catalog.otilm.com/v1\n", "apiVersion: catalog.otilm.com/v2\n",
			func(index *catalog.Index) *string { return &index.Products[0].Releases[0].SHA256 },
			"the file is a catalog.otilm.com/v2 ReleaseManifest, not a catalog.otilm.com/v1 ReleaseManifest"},
		"advisory of another kind": {advisoryPath, "kind: Advisory\n", "kind: Publisher\n",
			func(index *catalog.Index) *string { return &index.Products[0].Advisories[0].SHA256 },
			"the file is a catalog.otilm.com/v1 Publisher, not a catalog.otilm.com/v1 Advisory"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir, key := signedCatalog(t, "")
			replaceInFile(t, dir, tc.rel, tc.old, tc.new)
			editIndex(t, dir, key, func(index *catalog.Index) { *tc.sum(index) = sha256File(t, dir, tc.rel) })
			if err := verify(dir, key); err == nil || !strings.Contains(err.Error(), tc.rel+": "+tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestVerifyRefusesTheSameKeyUnderTwoIDs(t *testing.T) {
	dir, key := signedCatalog(t, "")
	copyFile(t, dir, "keys/catalog-2026.pub", "keys/catalog-2027.pub")
	editIndex(t, dir, key, func(index *catalog.Index) {
		second := index.Keys[0]
		second.ID, second.Path = "catalog-2027", "keys/catalog-2027.pub"
		index.Keys = append(index.Keys, second)
	})
	if err := verify(dir, key); err == nil || !strings.Contains(err.Error(), "keys/catalog-2027.pub: the same key as catalog-2026") {
		t.Errorf("got %v", err)
	}
}

func TestVerifyStopsWhenTheIndexIsNotAuthentic(t *testing.T) {
	dir, _ := signedCatalog(t, "")
	other, _ := registrytest.NewKey(t)
	remove(t, dir, releasePath)
	err := verify(dir, other)
	if err == nil || !strings.Contains(err.Error(), "index.json: the signature does not verify with any --key") || strings.Contains(err.Error(), releasePath) {
		t.Errorf("got %v", err)
	}
}

func TestVerifyMissingDir(t *testing.T) {
	if _, err := catalog.Verify(filepath.Join(t.TempDir(), "missing"), nil, now); err == nil {
		t.Error("no error for a missing directory")
	}
}
