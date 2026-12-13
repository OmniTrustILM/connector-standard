package main

import (
	"bytes"
	"crypto/ecdsa"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"go.yaml.in/yaml/v3"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/catalog/catalogtest"
	"github.com/OmniTrustILM/connector-standard/internal/registry"
	"github.com/OmniTrustILM/connector-standard/internal/registry/registrytest"
)

const resolvedRelease = "products/example/example-authority-connector/releases/1.2.0.yaml"

// resolveFixture is a catalog without releases whose publisher signs with key,
// and a registry for the artifacts of the releases a test adds.
type resolveFixture struct {
	dir string
	reg *registrytest.Registry
	key *ecdsa.PrivateKey
	pub []byte
}

func newResolveFixture(t *testing.T) *resolveFixture {
	t.Helper()
	f := &resolveFixture{dir: t.TempDir(), reg: registrytest.New(t)}
	f.key, f.pub = registrytest.NewKey(t)
	catalogtest.Write(t, f.dir, f.pub)
	if err := os.RemoveAll(filepath.Join(f.dir, "products")); err != nil {
		t.Fatal(err)
	}
	return f
}

// pushImage pushes a linux/amd64 and linux/arm64 index to repo, signs it with
// signer and returns it as the manifest records it.
func (f *resolveFixture) pushImage(t *testing.T, repo string, signer *ecdsa.PrivateKey) catalog.Image {
	t.Helper()
	digest := f.reg.PushIndex(t, repo+":1.2.0", "amd64", "arm64")
	f.reg.Sign(t, repo, digest, signer)
	return catalog.Image{Ref: f.reg.Host + "/" + repo, Tag: "1.2.0", Digest: digest.String(), Platforms: indexPlatforms(t, f.reg.Host+"/"+repo+"@"+digest.String())}
}

func (f *resolveFixture) pushChart(t *testing.T, repo string, signer *ecdsa.PrivateKey) *catalog.Chart {
	t.Helper()
	digest := f.reg.PushChart(t, repo+":1.2.0")
	f.reg.Sign(t, repo, digest, signer)
	return &catalog.Chart{Ref: "oci://" + f.reg.Host + "/" + repo, Version: "1.2.0", Digest: digest.String()}
}

// writeRelease writes release 1.2.0 with artifacts signed by signer, an image,
// a companion image and a chart, and returns the manifest's path.
func (f *resolveFixture) writeRelease(t *testing.T, signer *ecdsa.PrivateKey, edit func(*catalog.Artifacts)) string {
	t.Helper()
	image := f.pushImage(t, "example/example-authority-connector", signer)
	artifacts := catalog.Artifacts{
		Image:           &image,
		CompanionImages: []catalog.CompanionImage{{Name: "helper", Image: f.pushImage(t, "example/helper", signer)}},
		Chart:           f.pushChart(t, "charts/example-authority-connector", signer),
	}
	if edit != nil {
		edit(&artifacts)
	}
	catalogtest.WriteRelease(t, f.dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0"})
	editYAML(t, filepath.Join(f.dir, resolvedRelease), func(m map[string]any) {
		m["artifacts"] = asYAML(t, artifacts)
		signatures := m["signatures"].(map[string]any)
		signatures["companionImages"] = []any{map[string]any{"name": "helper", "keyId": signatures["image"].(map[string]any)["keyId"]}}
	})
	return resolvedRelease
}

func indexPlatforms(t *testing.T, ref string) []catalog.Platform {
	t.Helper()
	r, err := name.ParseReference(ref)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := remote.Get(r)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := v1.ParseIndexManifest(bytes.NewReader(desc.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	var out []catalog.Platform
	for _, m := range idx.Manifests {
		if m.Platform.OS != "unknown" {
			out = append(out, catalog.Platform{OS: m.Platform.OS, Arch: m.Platform.Architecture, Digest: m.Digest.String()})
		}
	}
	return out
}

func asYAML(t *testing.T, v any) any {
	t.Helper()
	raw, err := yaml.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := yaml.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func editYAML(t *testing.T, path string, edit func(map[string]any)) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	if raw, err = yaml.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogResolvePasses(t *testing.T) {
	f := newResolveFixture(t)
	f.writeRelease(t, f.key, nil)
	code, out, errOut := runCmd(t, "catalog", "resolve", f.dir)
	if code != exitOK || !strings.Contains(out, "1 release resolved") {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
}

func TestCatalogResolveRefusesAnotherSigner(t *testing.T) {
	f := newResolveFixture(t)
	other, _ := registrytest.NewKey(t)
	rel := f.writeRelease(t, other, nil)
	code, _, errOut := runCmd(t, "catalog", "resolve", f.dir)
	if code != exitFindings || !strings.Contains(errOut, rel+": /artifacts/image:") || !strings.Contains(errOut, "verifies with the given keys") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	for _, at := range []string{"/artifacts/companionImages/0:", "/artifacts/chart:"} {
		if !strings.Contains(errOut, rel+": "+at) {
			t.Errorf("no problem at %s: %s", at, errOut)
		}
	}
}

func TestCatalogResolveRefusesAnotherRecordedKey(t *testing.T) {
	f := newResolveFixture(t)
	second, secondPub := registrytest.NewKey(t)
	editYAML(t, filepath.Join(f.dir, "publishers", "example.yaml"), func(m map[string]any) {
		m["keys"] = append(m["keys"].([]any), string(secondPub))
	})
	rel := f.writeRelease(t, second, nil)
	code, _, errOut := runCmd(t, "catalog", "resolve", f.dir)
	if code != exitFindings || !strings.Contains(errOut, rel+": /artifacts/image:") || !strings.Contains(errOut, "verifies with the given keys") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestCatalogResolveRefusesMissingDigest(t *testing.T) {
	f := newResolveFixture(t)
	missing := "sha256:" + strings.Repeat("0", 64)
	rel := f.writeRelease(t, f.key, func(a *catalog.Artifacts) { a.Image.Digest, a.Chart.Digest = missing, missing })
	code, _, errOut := runCmd(t, "catalog", "resolve", f.dir)
	if code != exitFindings || !strings.Contains(errOut, rel+": /artifacts/image:") || !strings.Contains(errOut, rel+": /artifacts/chart:") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestCatalogResolveRefusesOtherPlatforms(t *testing.T) {
	f := newResolveFixture(t)
	rel := f.writeRelease(t, f.key, func(a *catalog.Artifacts) {
		a.Image.Platforms = a.Image.Platforms[:1]
		a.CompanionImages[0].Platforms[0].Digest = "sha256:" + strings.Repeat("1", 64)
	})
	code, _, errOut := runCmd(t, "catalog", "resolve", f.dir)
	for _, at := range []string{"/artifacts/image/platforms:", "/artifacts/companionImages/0/platforms:"} {
		if code != exitFindings || !strings.Contains(errOut, rel+": "+at+" the registry reports linux/") {
			t.Errorf("exit %d, no problem at %s: %s", code, at, errOut)
		}
	}
}

func TestCatalogResolveRefusesAnotherChartVersion(t *testing.T) {
	f := newResolveFixture(t)
	rel := f.writeRelease(t, f.key, func(a *catalog.Artifacts) { a.Chart.Version = "1.2.1" })
	code, _, errOut := runCmd(t, "catalog", "resolve", f.dir)
	if code != exitFindings || !strings.Contains(errOut, rel+": /artifacts/chart/version: the chart's version is 1.2.0") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestCatalogResolveComparesArmVariants(t *testing.T) {
	f := newResolveFixture(t)
	repo := "example/arm-connector"
	var platforms []catalog.Platform
	var children []v1.Descriptor
	for _, variant := range []string{"v6", "v7"} {
		digest := f.reg.PushImageForVariant(t, repo+":"+variant, "linux", "arm", variant)
		platforms = append(platforms, catalog.Platform{OS: "linux", Arch: "arm", Variant: variant, Digest: digest.String()})
		children = append(children, v1.Descriptor{MediaType: types.DockerManifestSchema2, Digest: digest, Size: 1, Platform: &v1.Platform{OS: "linux", Architecture: "arm", Variant: variant}})
	}
	index := f.reg.PushRawIndex(t, repo+":1.2.0", children...)
	f.reg.Sign(t, repo, index, f.key)
	image := catalog.Image{Ref: f.reg.Host + "/" + repo, Tag: "1.2.0", Digest: index.String(), Platforms: platforms}

	f.writeRelease(t, f.key, func(a *catalog.Artifacts) { a.Image = &image })
	if code, out, errOut := runCmd(t, "catalog", "resolve", f.dir); code != exitOK {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}

	rel := f.writeRelease(t, f.key, func(a *catalog.Artifacts) {
		a.Image = &catalog.Image{Ref: image.Ref, Tag: image.Tag, Digest: image.Digest, Platforms: []catalog.Platform{platforms[1], platforms[0]}}
		a.Image.Platforms[0].Variant = "v6"
	})
	code, _, errOut := runCmd(t, "catalog", "resolve", f.dir)
	want := rel + ": /artifacts/image/platforms: the registry reports linux/arm/v6@" + platforms[0].Digest + ", linux/arm/v7@" + platforms[1].Digest
	if code != exitFindings || !strings.Contains(errOut, want) {
		t.Errorf("exit %d, want %q: %s", code, want, errOut)
	}
}

func TestCatalogResolveRefusesBadChartRef(t *testing.T) {
	f := newResolveFixture(t)
	rel := f.writeRelease(t, f.key, func(a *catalog.Artifacts) { a.Chart.Ref = strings.TrimPrefix(a.Chart.Ref, "oci://") })
	code, _, errOut := runCmd(t, "catalog", "resolve", f.dir)
	if code != exitFindings || !strings.Contains(errOut, rel+": /artifacts/chart/ref:") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestCatalogResolveBase(t *testing.T) {
	dir := t.TempDir()
	_, pub := registrytest.NewKey(t)
	catalogtest.Write(t, dir, pub)
	if code, _, errOut := runCmd(t, "catalog", "index", dir); code != exitOK {
		t.Fatalf("index: exit %d: %s", code, errOut)
	}
	base := filepath.Join(dir, catalog.IndexFile)
	code, out, errOut := runCmd(t, "catalog", "resolve", "--base", base, dir)
	if code != exitOK || !strings.Contains(out, "0 releases resolved") {
		t.Errorf("only listed releases: exit %d, %s%s", code, out, errOut)
	}

	catalogtest.WriteRelease(t, dir, catalogtest.Release{ID: "example-authority-connector", Version: "1.2.0", Publisher: "unknown"})
	code, _, errOut = runCmd(t, "catalog", "resolve", "--base", base, dir)
	if code != exitFindings || !strings.Contains(errOut, "products/unknown/example-authority-connector/releases/1.2.0.yaml: ") || !strings.Contains(errOut, "publishers/unknown.yaml") {
		t.Errorf("new release of an unknown publisher: exit %d, %s", code, errOut)
	}
}

func TestCatalogResolveUsage(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"catalog", "resolve"},
		{"catalog", "resolve", "--nope", dir},
		{"catalog", "resolve", filepath.Join(dir, "missing")},
		{"catalog", "resolve", "--base", filepath.Join(dir, "missing.json"), dir},
	} {
		if code, _, _ := runCmd(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	catalogtest.WriteFile(t, dir, "products/example/example-authority-connector/releases/1.0.0.yaml", "{")
	if code, _, errOut := runCmd(t, "catalog", "resolve", dir); code != exitFindings || !strings.Contains(errOut, "releases/1.0.0.yaml:") {
		t.Errorf("unparsable release: exit %d, %s", code, errOut)
	}
}

func TestCatalogResolveUsesTheRecordedKey(t *testing.T) {
	f := newResolveFixture(t)
	second, secondPub := registrytest.NewKey(t)
	editYAML(t, filepath.Join(f.dir, "publishers", "example.yaml"), func(m map[string]any) {
		m["keys"] = append(m["keys"].([]any), string(secondPub))
	})
	secondKey, err := registry.ParseKey(secondPub)
	if err != nil {
		t.Fatal(err)
	}
	rel := f.writeRelease(t, f.key, func(a *catalog.Artifacts) {
		for _, img := range []catalog.Image{*a.Image, a.CompanionImages[0].Image} {
			f.reg.Sign(t, strings.TrimPrefix(img.Ref, f.reg.Host+"/"), mustHash(t, img.Digest), second)
		}
		f.reg.Sign(t, strings.TrimPrefix(a.Chart.Ref, "oci://"+f.reg.Host+"/"), mustHash(t, a.Chart.Digest), second)
	})
	editYAML(t, filepath.Join(f.dir, rel), func(m map[string]any) {
		s := m["signatures"].(map[string]any)
		s["image"] = map[string]any{"keyId": secondKey.ID}
		s["chart"] = map[string]any{"keyId": secondKey.ID}
		s["companionImages"] = []any{map[string]any{"name": "helper", "keyId": secondKey.ID}}
	})
	for range 5 {
		if code, out, errOut := runCmd(t, "catalog", "resolve", f.dir); code != exitOK {
			t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
		}
	}
}

func mustHash(t *testing.T, s string) v1.Hash {
	t.Helper()
	h, err := v1.NewHash(s)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestCatalogResolveRefusesARecordedKeyThePublisherLacks(t *testing.T) {
	f := newResolveFixture(t)
	rel := f.writeRelease(t, f.key, nil)
	editYAML(t, filepath.Join(f.dir, rel), func(m map[string]any) {
		m["signatures"].(map[string]any)["chart"] = map[string]any{"keyId": "sha256:" + strings.Repeat("0", 64)}
	})
	code, _, errOut := runCmd(t, "catalog", "resolve", f.dir)
	if code != exitFindings || !strings.Contains(errOut, rel+": /signatures/chart/keyId:") || !strings.Contains(errOut, "not a key of the publisher") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestCatalogResolveSkipsArtifactsOfARetiredKey(t *testing.T) {
	f := newResolveFixture(t)
	rel := f.writeRelease(t, f.key, nil)
	retired := "sha256:" + strings.Repeat("0", 64)
	editYAML(t, filepath.Join(f.dir, rel), func(m map[string]any) {
		m["signatures"].(map[string]any)["chart"] = map[string]any{"keyId": retired}
	})
	editYAML(t, filepath.Join(f.dir, "publishers", "example.yaml"), func(m map[string]any) {
		m["retiredKeys"] = []any{map[string]any{"id": retired, "retired": "2026-06-01T00:00:00Z"}}
	})
	if code, out, errOut := runCmd(t, "catalog", "resolve", f.dir); code != exitOK || !strings.Contains(errOut, rel+": /signatures/chart/keyId: retired key") {
		t.Errorf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
}

func TestCatalogResolveRefusesAnUnreadableProduct(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	f := newResolveFixture(t)
	f.writeRelease(t, f.key, nil)
	dir := filepath.Join(f.dir, "products", "example")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if code, out, errOut := runCmd(t, "catalog", "resolve", f.dir); code != exitUsage || !strings.Contains(errOut, "products/example") {
		t.Errorf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
}
