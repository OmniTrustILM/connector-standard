//go:build integration

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/catalog/catalogtest"
)

func cosign(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("cosign", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "COSIGN_PASSWORD=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cosign %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func TestCatalogVerifiesCosignBundles(t *testing.T) {
	if _, err := exec.LookPath("cosign"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("cosign is not installed")
		}
		t.Skip("cosign is not installed")
	}
	keys := t.TempDir()
	cosign(t, keys, "generate-key-pair")
	pub, err := os.ReadFile(filepath.Join(keys, "cosign.pub"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	catalogtest.Write(t, dir, pub)
	if code, _, errOut := runCmd(t, "catalog", "index", dir); code != exitOK {
		t.Fatalf("index: exit %d: %s", code, errOut)
	}
	for _, rel := range append(catalogtest.Listed(t, dir), catalog.IndexFile) {
		cosign(t, dir, "sign-blob", "--key", filepath.Join(keys, "cosign.key"),
			"--use-signing-config=false", "--tlog-upload=false", "--yes",
			"--bundle", rel+catalog.BundleSuffix, rel)
	}
	keyFile := filepath.Join(keys, "cosign.pub")
	if code, out, errOut := runCmd(t, "catalog", "verify", "--key", keyFile, dir); code != exitOK {
		t.Fatalf("verify: exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}

	manifest := filepath.Join(dir, "products", "example", "example-discovery-connector", "releases", "2.0.0.yaml")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	raw[0] ^= 1
	if err := os.WriteFile(manifest, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runCmd(t, "catalog", "verify", "--key", keyFile, dir)
	if code != exitFindings || !strings.Contains(errOut, "releases/2.0.0.yaml: sha256 is") {
		t.Errorf("verify after editing one byte: exit %d, %s", code, errOut)
	}
}
