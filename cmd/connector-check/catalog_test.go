package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/catalog/catalogtest"
	"github.com/OmniTrustILM/connector-standard/internal/registry/registrytest"
)

// signedCatalogDir writes, indexes and signs the fixture catalog through the
// command and returns its directory and the public key file.
func signedCatalogDir(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	key, pub := registrytest.NewKey(t)
	catalogtest.Write(t, dir, pub)
	if code, _, errOut := runCmd(t, "catalog", "index", dir); code != exitOK {
		t.Fatalf("index: exit %d: %s", code, errOut)
	}
	catalogtest.Sign(t, dir, key)
	keyFile := filepath.Join(t.TempDir(), "catalog.pub")
	if err := os.WriteFile(keyFile, pub, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, keyFile
}

func TestCatalogIndex(t *testing.T) {
	dir := t.TempDir()
	_, pub := registrytest.NewKey(t)
	catalogtest.Write(t, dir, pub)
	if code, _, _ := runCmd(t, "catalog", "index", "--check", dir); code != exitFindings {
		t.Errorf("--check without index.json: exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, catalog.IndexFile)); err == nil {
		t.Fatal("--check wrote index.json")
	}
	code, out, _ := runCmd(t, "catalog", "index", dir)
	if code != exitOK || !strings.Contains(out, "wrote") {
		t.Fatalf("index: exit %d, %s", code, out)
	}
	code, out, _ = runCmd(t, "catalog", "index", "--check", dir)
	if code != exitOK || !strings.Contains(out, "up to date") {
		t.Errorf("--check after index: exit %d, %s", code, out)
	}
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0"})
	code, _, errOut := runCmd(t, "catalog", "index", "--check", dir)
	if code != exitFindings || !strings.Contains(errOut, "index.json would change") {
		t.Errorf("--check after a new release: exit %d, %s", code, errOut)
	}
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.3.0", Repository: "https://git.example.com/other/example-authority-connector"})
	code, _, errOut = runCmd(t, "catalog", "index", dir)
	if code != exitFindings || !strings.Contains(errOut, "releases/1.3.0.yaml: repository") {
		t.Errorf("refused catalog: exit %d, %s", code, errOut)
	}
}

func TestCatalogIndexBase(t *testing.T) {
	dir := t.TempDir()
	_, pub := registrytest.NewKey(t)
	catalogtest.Write(t, dir, pub)
	if code, _, errOut := runCmd(t, "catalog", "index", dir); code != exitOK {
		t.Fatalf("index: exit %d: %s", code, errOut)
	}
	base := filepath.Join(t.TempDir(), "base.json")
	raw, err := os.ReadFile(filepath.Join(dir, catalog.IndexFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runCmd(t, "catalog", "index", "--check", "--base", base, dir); code != exitOK {
		t.Fatalf("unchanged: exit %d, %s%s", code, out, errOut)
	}
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.0.0", Name: "Changed"})
	catalogtest.WriteFile(t, dir, catalog.IndexFile, "{}\n")
	code, _, errOut := runCmd(t, "catalog", "index", "--check", "--base", base, dir)
	if code != exitFindings || !strings.Contains(errOut, "releases/1.0.0.yaml: changed since the base index") {
		t.Errorf("changed release: exit %d, %s", code, errOut)
	}
	if code, _, _ := runCmd(t, "catalog", "index", "--base", filepath.Join(t.TempDir(), "missing.json"), dir); code != exitUsage {
		t.Errorf("missing base: exit %d", code)
	}
}

func TestCatalogIndexReplacesIndexFile(t *testing.T) {
	dir := t.TempDir()
	_, pub := registrytest.NewKey(t)
	catalogtest.Write(t, dir, pub)
	path := filepath.Join(dir, catalog.IndexFile)
	if code, _, errOut := runCmd(t, "catalog", "index", dir); code != exitOK {
		t.Fatalf("exit %d, %s", code, errOut)
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0"})
	if code, _, errOut := runCmd(t, "catalog", "index", dir); code != exitOK {
		t.Fatalf("exit %d, %s", code, errOut)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("left %s behind", e.Name())
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 || info.Size() < 10 {
		t.Errorf("index.json %v, %v", info, err)
	}
}

func TestCatalogVerifyDirectory(t *testing.T) {
	dir, keyFile := signedCatalogDir(t)
	code, out, errOut := runCmd(t, "catalog", "verify", "--key", keyFile, dir)
	if code != exitOK || out != "catalog example-catalog serial 1 verified\n" {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	catalogtest.WriteFile(t, dir, "publishers/example.yaml", "changed\n")
	code, _, errOut = runCmd(t, "catalog", "verify", "--key", keyFile, dir)
	if code != exitFindings || !strings.Contains(errOut, "publishers/example.yaml: sha256 is") {
		t.Errorf("exit %d, %s", code, errOut)
	}
}

// catalogFiles returns every file of the catalog in dir as artifact files.
func catalogFiles(t *testing.T, dir string) []registrytest.File {
	t.Helper()
	var files []registrytest.File
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path)
		files = append(files, registrytest.File{Title: filepath.ToSlash(rel), Data: data})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestCatalogVerifyOCI(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	reg := registrytest.New(t)
	dir, keyFile := signedCatalogDir(t)
	files := catalogFiles(t, dir)
	reg.PushFiles(t, "example/connector-catalog:1", files...)
	code, out, errOut := runCmd(t, "catalog", "verify", "--key", keyFile, reg.Host+"/example/connector-catalog:1")
	if code != exitOK || !strings.Contains(out, "verified") {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}

	reg.PushFiles(t, "example/connector-catalog:extra", append(files, registrytest.File{Title: "products/example/extra.yaml", Data: []byte("x: 1\n")})...)
	code, _, errOut = runCmd(t, "catalog", "verify", "--key", keyFile, reg.Host+"/example/connector-catalog:extra")
	if code != exitFindings || !strings.Contains(errOut, "products/example/extra.yaml: not listed") {
		t.Errorf("unlisted file: exit %d, %s", code, errOut)
	}

	reg.PushFiles(t, "example/connector-catalog:escape", append(files, registrytest.File{Title: "../outside.yaml", Data: []byte("x: 1\n")})...)
	code, _, errOut = runCmd(t, "catalog", "verify", "--key", keyFile, reg.Host+"/example/connector-catalog:escape")
	if code != exitUsage || !strings.Contains(errOut, `title "../outside.yaml" is not a relative path inside the catalog`) {
		t.Errorf("layer title with ..: exit %d, %s", code, errOut)
	}
}

func TestCatalogVerifyPullsOnlyMissingRegistryReferences(t *testing.T) {
	_, keyFile := signedCatalogDir(t)
	t.Chdir(t.TempDir())
	if err := os.WriteFile("registry.test", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for input, want := range map[string]string{
		"registry.test":           "registry.test must be a directory",
		"registry.test/catalog:1": "not a directory",
		"example/catalog:1":       "no such file or directory",
		"missing-catalog":         "no such file or directory",
	} {
		code, _, errOut := runCmd(t, "catalog", "verify", "--key", keyFile, input)
		if code != exitUsage || !strings.Contains(errOut, want) {
			t.Errorf("%s: exit %d, %s", input, code, errOut)
		}
	}
}

func TestIsRegistryReference(t *testing.T) {
	for ref, want := range map[string]bool{
		"registry.example/catalog:1": true,
		"127.0.0.1:5000/catalog:1":   true,
		"localhost/catalog:1":        true,
		"example/catalog:1":          false,
		"catalog":                    false,
		"registry.example/Catalog":   false,
		"./registry.example/catalog": false,
	} {
		if got := isRegistryReference(ref); got != want {
			t.Errorf("%s: got %t", ref, got)
		}
	}
}

func TestCatalogUsage(t *testing.T) {
	_, keyFile := signedCatalogDir(t)
	notKey := filepath.Join(t.TempDir(), "not.pem")
	if err := os.WriteFile(notKey, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]string{
		"no subcommand":      {"catalog"},
		"unknown subcommand": {"catalog", "publish"},
		"index without dir":  {"catalog", "index"},
		"index missing dir":  {"catalog", "index", filepath.Join(t.TempDir(), "missing")},
		"index bad flag":     {"catalog", "index", "--nope", "."},
		"verify without key": {"catalog", "verify", "."},
		"verify bad flag":    {"catalog", "verify", "--nope", "."},
		"verify missing key": {"catalog", "verify", "--key", filepath.Join(t.TempDir(), "missing.pem"), "."},
		"verify invalid key": {"catalog", "verify", "--key", notKey, "."},
		"verify invalid ref": {"catalog", "verify", "--key", keyFile, "not a reference"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			if code, _, _ := runCmd(t, args...); code != exitUsage {
				t.Errorf("exit %d, want %d", code, exitUsage)
			}
		})
	}
}
