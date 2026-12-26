package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/gitsource/gittest"
	"github.com/OmniTrustILM/connector-standard/internal/registry/registrytest"
)

const (
	releaseNotes = "../../testdata/release/notes.md"
	appRepo      = "example/example-authority-connector"
)

type releaseFixture struct {
	reg                   *registrytest.Registry
	keyFile               string
	image, sidecar, chart string
}

// newReleaseFixture runs a registry holding the signed image (amd64, arm64),
// companion image and chart of the fixture connector at 1.2.0.
func newReleaseFixture(t *testing.T) *releaseFixture {
	t.Helper()
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	f := &releaseFixture{reg: reg, keyFile: filepath.Join(t.TempDir(), "key.pub")}
	if err := os.WriteFile(f.keyFile, pub, 0o644); err != nil {
		t.Fatal(err)
	}
	image := reg.PushIndex(t, appRepo+":1.2.0", "amd64", "arm64")
	reg.Sign(t, appRepo, image, priv)
	sidecar := reg.PushIndex(t, "example/example-sidecar:2.0.0", "amd64", "arm64")
	reg.Sign(t, "example/example-sidecar", sidecar, priv)
	chart := reg.PushChart(t, "charts/example-authority-connector:1.2.0")
	reg.Sign(t, "charts/example-authority-connector", chart, priv)
	f.image, f.sidecar, f.chart = image.String(), sidecar.String(), chart.String()
	return f
}

// repo builds a Git repository of the fixture connector, tagged v1.2.0, after
// edit changes its files.
func (f *releaseFixture) repo(t *testing.T, edit func(dir string)) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/release/repo")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "connector.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(raw), "REGISTRY", f.reg.Host)), 0o644); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(dir)
	}
	gittest.Init(t, dir)
	gittest.Git(t, dir, "remote", "add", "origin", "git@git.example.com:example/example-authority-connector.git")
	gittest.Git(t, dir, "tag", "v1.2.0")
	return dir
}

func editDescription(t *testing.T, dir, description string) {
	t.Helper()
	path := filepath.Join(dir, "connector.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := regexp.MustCompile(`(?m)^  description: .*$`).ReplaceAllString(string(raw), "  description: "+description)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *releaseFixture) args(extra ...string) []string {
	return append([]string{"release-manifest", "--key", f.keyFile, "--chart-repository", "oci://" + f.reg.Host + "/charts", "--chart-version", "1.2.0"}, extra...)
}

func TestReleaseManifest(t *testing.T) {
	f := newReleaseFixture(t)
	dir := f.repo(t, nil)
	commit := gittest.Git(t, dir, "rev-parse", "HEAD")
	editDescription(t, dir, "Committed after the tag.")
	gittest.Commit(t, dir)
	editDescription(t, dir, "Not committed.")
	out := filepath.Join(t.TempDir(), "manifest.yaml")

	code, stdout, stderr := runCmd(t, f.args("--ref", "v1.2.0", "--publisher", "example", "--notes-file", releaseNotes, "--out", out, dir)...)
	if code != 0 || stdout != "" {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := catalog.ValidateReleaseManifest(raw); err != nil || len(v) != 0 {
		t.Fatalf("violations %v %v", v, err)
	}
	m, err := catalog.ParseReleaseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	wantSource := catalog.Source{
		Repository: "https://git.example.com/example/example-authority-connector",
		Commit:     commit, Tag: "v1.2.0", Date: gittest.CommitTime, Visibility: "public",
	}
	if m.Source != wantSource || m.Version != "1.2.0" || m.Publisher != "example" || m.CreatedBy != "connector-check dev" {
		t.Errorf("source %+v, version %s, publisher %s, createdBy %s", m.Source, m.Version, m.Publisher, m.CreatedBy)
	}
	a := m.Artifacts
	if a.Image.Digest != f.image || a.CompanionImages[0].Digest != f.sidecar || a.Chart.Digest != f.chart {
		t.Errorf("digests %s %s %s, registry has %s %s %s", a.Image.Digest, a.CompanionImages[0].Digest, a.Chart.Digest, f.image, f.sidecar, f.chart)
	}
	if md, _ := m.Descriptor["metadata"].(map[string]any); md["description"] != "A fictional connector for release manifest tests." {
		t.Errorf("descriptor not from the tag: %v", md["description"])
	}
	if len(m.Changes) != 2 || strings.Contains(m.ReleaseNotes, "ilm:changes") {
		t.Errorf("changes %+v, notes %q", m.Changes, m.ReleaseNotes)
	}
	if strings.Count(string(raw), "2026-") != 1 {
		t.Errorf("a time stamp other than the commit date:\n%s", raw)
	}
}

func TestReleaseManifestVersion(t *testing.T) {
	f := newReleaseFixture(t)
	dir := f.repo(t, nil)
	repoURL := "https://git.example.com/example/other.git"

	code, stdout, stderr := runCmd(t, f.args("--ref", "v1.2.0", "--version", "1.2.1", "--image-tag", "1.2.0", "--repository", repoURL, "--visibility", "internal", dir)...)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	m, err := catalog.ParseReleaseManifest([]byte(stdout))
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "1.2.1" || m.Source.Tag != "v1.2.0" || m.Source.Repository != "https://git.example.com/example/other" || m.Source.Visibility != "internal" {
		t.Errorf("version %s, source %+v", m.Version, m.Source)
	}

	code, _, stderr = runCmd(t, f.args("--ref", "main", dir)...)
	if code != 2 || !strings.Contains(stderr, "give --version") {
		t.Errorf("no version: exit %d, %s", code, stderr)
	}
}

func TestReleaseManifestRefusesCheckErrors(t *testing.T) {
	f := newReleaseFixture(t)
	dir := f.repo(t, func(dir string) {
		if err := os.Remove(filepath.Join(dir, "docs/site/overview.md")); err != nil {
			t.Fatal(err)
		}
	})
	code, stdout, stderr := runCmd(t, f.args("--ref", "v1.2.0", dir)...)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "does not pass check") {
		t.Errorf("exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}

func TestReleaseManifestRefusesLinksLeavingTheRepository(t *testing.T) {
	f := newReleaseFixture(t)
	dir := f.repo(t, func(dir string) {
		outside := filepath.Join(t.TempDir(), "outside.svg")
		if err := os.Rename(filepath.Join(dir, "icon.svg"), outside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "icon.svg")); err != nil {
			t.Fatal(err)
		}
	})
	code, stdout, stderr := runCmd(t, f.args("--ref", "v1.2.0", dir)...)
	if code != 2 || stdout != "" || !strings.Contains(stderr, "icon.svg: the link") || !strings.Contains(stderr, "points outside the repository") {
		t.Errorf("exit %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}

func TestReleaseManifestRefusesUnverifiedArtifacts(t *testing.T) {
	f := newReleaseFixture(t)
	dir := f.repo(t, nil)
	_, otherPub := registrytest.NewKey(t)
	otherKey := filepath.Join(t.TempDir(), "other.pub")
	if err := os.WriteFile(otherKey, otherPub, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runCmd(t, "release-manifest", "--key", otherKey, "--chart-version", "1.2.0", "--ref", "v1.2.0", dir)
	if code != 2 || !strings.Contains(stderr, f.reg.Host+"/"+appRepo+":1.2.0") {
		t.Errorf("wrong key: exit %d, %s", code, stderr)
	}
	code, _, stderr = runCmd(t, f.args("--ref", "v1.2.0", "--chart-version", "9.9.9", dir)...)
	if code != 2 || !strings.Contains(stderr, "charts/example-authority-connector:9.9.9") {
		t.Errorf("missing chart: exit %d, %s", code, stderr)
	}
}

func TestReleaseManifestUsage(t *testing.T) {
	f := newReleaseFixture(t)
	dir := f.repo(t, nil)
	broken := filepath.Join(t.TempDir(), "broken.pub")
	if err := os.WriteFile(broken, []byte("not a key"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"release-manifest"}, "--repository without one"},
		{[]string{"release-manifest", "a", "b"}, "--repository without one"},
		{[]string{"release-manifest", "--repository", "http://git.example.com/example/repo"}, "https URL"},
		{[]string{"release-manifest", "--no-such-flag", dir}, "no-such-flag"},
		{[]string{"release-manifest", "--ref", "no-such-ref", dir}, "no-such-ref"},
		{[]string{"release-manifest", "--ref", "v1.2.0", "--key", broken, dir}, "key " + broken},
		{[]string{"release-manifest", "--ref", "v1.2.0", "--key", filepath.Join(dir, "missing.pub"), dir}, "missing.pub"},
		{[]string{"release-manifest", "--ref", "v1.2.0", "--notes-file", filepath.Join(dir, "missing.md"), dir}, "missing.md"},
		{[]string{"release-manifest", "--ref", "v1.2.0", "--repository", "https://user:secret@git.example.com/x", dir}, "credentials"},
		{f.args("--ref", "v1.2.0", "--visibility", "secret", dir), "/source/visibility"},
		{f.args("--ref", "v1.2.0", "--out", filepath.Join(dir, "no", "such", "dir"), dir), "no such"},
	} {
		code, _, stderr := runCmd(t, tc.args...)
		if code != 2 || !strings.Contains(stderr, tc.want) {
			t.Errorf("%v: exit %d, %s", tc.args, code, stderr)
		}
	}
}

func TestReleaseManifestWithoutDescriptor(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gittest.Init(t, dir)
	code, _, stderr := runCmd(t, "release-manifest", "--version", "1.0.0", "--repository", "https://git.example.com/example/x", dir)
	if code != 1 || !strings.Contains(stderr, "LAYOUT-001") || !strings.Contains(stderr, "does not pass check") {
		t.Errorf("exit %d, %s", code, stderr)
	}
}

func TestReleaseManifestRefusesCredentialsBeforeCloning(t *testing.T) {
	for _, repo := range []string{"https://user:s3cret@127.0.0.1:1/example/x", "https://s3cret@127.0.0.1:1/example/x"} {
		code, _, stderr := runCmd(t, "release-manifest", "--repository", repo)
		if code != 2 || !strings.Contains(stderr, "credentials") || strings.Contains(stderr, "s3cret") {
			t.Errorf("%s: exit %d, %s", repo, code, stderr)
		}
	}
}

func TestReleaseManifestInstallersFile(t *testing.T) {
	f := newReleaseFixture(t)
	dir := f.repo(t, func(dir string) {
		path := filepath.Join(dir, "connector.yaml")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		edited := strings.Replace(string(raw), "    kubernetes:\n", "    external:\n      artifacts:\n        - { name: installer, type: msi }\n    kubernetes:\n", 1)
		if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	sha := strings.Repeat("a", 64)
	installers := filepath.Join(t.TempDir(), "installers.json")
	entry := `[{"name": "installer", "url": "https://downloads.example.com/installer.msi", "sha256": "` + sha + `", "signed": false}]`
	if err := os.WriteFile(installers, []byte(entry), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCmd(t, f.args("--ref", "v1.2.0", "--installers-file", installers, dir)...)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	m, err := catalog.ParseReleaseManifest([]byte(stdout))
	if err != nil {
		t.Fatal(err)
	}
	want := catalog.ExternalArtifact{Name: "installer", URL: "https://downloads.example.com/installer.msi", SHA256: sha}
	if len(m.Artifacts.External) != 1 || m.Artifacts.External[0] != want {
		t.Errorf("external %+v", m.Artifacts.External)
	}

	for _, path := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		args := f.args("--ref", "v1.2.0", dir)
		if path != "" {
			args = f.args("--ref", "v1.2.0", "--installers-file", path, dir)
		}
		if code, _, _ := runCmd(t, args...); code != 2 {
			t.Errorf("installers file %q: exit %d", path, code)
		}
	}
}
