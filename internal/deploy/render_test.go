package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeHelm = `#!/bin/sh
echo "$@" >> "$HELM_LOG"
if [ -n "$HELM_FAIL" ]; then
  echo "$HELM_FAIL" >&2
  exit 1
fi
if [ "$1" = "dependency" ]; then
  if [ -n "$HELM_REQUIRE" ] && [ ! -e "$3/$HELM_REQUIRE" ]; then
    echo "missing $HELM_REQUIRE" >&2
    exit 1
  fi
  mkdir "$3/charts"
  exit 0
fi
echo "kind: Deployment"
`

// useFakeHelm puts a helm stand-in first on PATH and returns the file its
// calls are recorded in.
func useFakeHelm(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "helm"), []byte(fakeHelm), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "calls")
	t.Setenv("HELM_LOG", log)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func writeChart(t *testing.T, chartYAML string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Chart.yaml"), chartYAML)
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func calls(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestRenderChartWithoutDependencies(t *testing.T) {
	log := useFakeHelm(t)
	chart := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")

	out, err := RenderChart(context.Background(), chart, ".")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) != "kind: Deployment" {
		t.Errorf("output: %q", out)
	}
	got := calls(t, log)
	if len(got) != 1 || !strings.HasPrefix(got[0], "template -- plain ") {
		t.Fatalf("calls: %v", got)
	}
	if work := strings.TrimPrefix(got[0], "template -- plain "); work == chart || work == "." {
		t.Error("helm ran on the checked chart, not on a copy")
	}
}

func TestRenderChartBuildsDependenciesOnTheCopy(t *testing.T) {
	log := useFakeHelm(t)
	chart := writeChart(t, "apiVersion: v2\nname: withdeps\nversion: 0.1.0\ndependencies:\n  - name: lib\n    version: 1.0.0\n    repository: oci://example.com/charts\n")

	if _, err := RenderChart(context.Background(), chart, "."); err != nil {
		t.Fatal(err)
	}
	got := calls(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[0], "dependency build ") || !strings.HasPrefix(got[1], "template -- withdeps ") {
		t.Fatalf("calls: %v", got)
	}
	build, template := strings.TrimPrefix(got[0], "dependency build "), strings.TrimPrefix(got[1], "template -- withdeps ")
	if build != template || build == chart {
		t.Errorf("both commands must run on the same temporary copy: %q %q (chart %q)", build, template, chart)
	}
	if _, err := os.Stat(filepath.Join(chart, "charts")); err == nil {
		t.Error("the checked chart was written to")
	}
	if _, err := os.Stat(build); err == nil {
		t.Error("the temporary copy was not removed")
	}
}

func TestRenderChartHelmFailureCarriesStderr(t *testing.T) {
	useFakeHelm(t)
	t.Setenv("HELM_FAIL", "Error: template exploded")
	chart := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")

	_, err := RenderChart(context.Background(), chart, ".")
	if err == nil || !strings.Contains(err.Error(), "template exploded") {
		t.Errorf("want helm's stderr in the error, got %v", err)
	}
}

func TestRenderChartHelmMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	chart := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")
	if _, err := RenderChart(context.Background(), chart, "."); !errors.Is(err, ErrHelmNotFound) {
		t.Errorf("want ErrHelmNotFound, got %v", err)
	}
}

const appWithLib = "apiVersion: v2\nname: app\nversion: 0.1.0\ndependencies:\n  - name: lib\n    version: 0.1.0\n    repository: %s\n"

func TestRenderChartResolvesSiblingDependencyInTheStage(t *testing.T) {
	log := useFakeHelm(t)
	t.Setenv("HELM_REQUIRE", "../lib/Chart.yaml")
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "charts/app/Chart.yaml"), fmt.Sprintf(appWithLib, "file://../lib"))
	writeFile(t, filepath.Join(repo, "charts/lib/Chart.yaml"), "apiVersion: v2\nname: lib\nversion: 0.1.0\ntype: library\n")
	writeFile(t, filepath.Join(repo, ".git/HEAD"), "ref: refs/heads/main\n")

	if _, err := RenderChart(context.Background(), repo, "charts/app"); err != nil {
		t.Fatal(err)
	}
	got := calls(t, log)
	if len(got) != 2 || !strings.HasSuffix(got[0], filepath.Join("charts", "app")) || !strings.HasSuffix(got[1], filepath.Join("charts", "app")) {
		t.Fatalf("calls: %v", got)
	}
	if strings.HasPrefix(got[0], "dependency build "+repo) {
		t.Error("helm ran in the repository, not in a staged copy")
	}
	if _, err := os.Stat(filepath.Join(repo, "charts/app/charts")); err == nil {
		t.Error("the repository was written to")
	}
}

func TestRenderChartRefusesDependencyOutsideTheRepository(t *testing.T) {
	useFakeHelm(t)
	for _, repository := range []string{"file://../../../outside", "file:///etc/charts/lib"} {
		repo := t.TempDir()
		writeFile(t, filepath.Join(repo, "charts/app/Chart.yaml"), fmt.Sprintf(appWithLib, repository))
		_, err := RenderChart(context.Background(), repo, "charts/app")
		if err == nil || !strings.Contains(err.Error(), "outside the repository") {
			t.Errorf("%s: got %v", repository, err)
		}
	}
}

func TestRenderChartRefusesSymlinkOutsideTheRepository(t *testing.T) {
	useFakeHelm(t)
	repo := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")
	outside := filepath.Join(t.TempDir(), "secret.txt")
	writeFile(t, outside, "secret")
	if err := os.Symlink(outside, filepath.Join(repo, "files.txt")); err != nil {
		t.Fatal(err)
	}
	_, err := RenderChart(context.Background(), repo, ".")
	if err == nil || !strings.Contains(err.Error(), "outside the repository") {
		t.Fatalf("got %v", err)
	}
}

func TestRenderChartStagesInsideSymlinksAndSkipsTheRest(t *testing.T) {
	log := useFakeHelm(t)
	t.Setenv("HELM_REQUIRE", "values-link.yaml")
	repo := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\ndependencies:\n  - name: x\n    repository: oci://example.com/x\n")
	writeFile(t, filepath.Join(repo, "values.yaml"), "a: 1\n")
	if err := os.Symlink("values.yaml", filepath.Join(repo, "values-link.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(repo, "dangling")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	for _, skipped := range []string{".git", "node_modules", "vendor"} {
		if err := os.MkdirAll(filepath.Join(repo, skipped), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(repo, skipped, "out")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := RenderChart(context.Background(), repo, "."); err != nil {
		t.Fatal(err)
	}
	if got := calls(t, log); len(got) != 2 {
		t.Fatalf("calls: %v", got)
	}
}

func TestRenderChartPathOutsideTheRepository(t *testing.T) {
	useFakeHelm(t)
	repo := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")
	if _, err := RenderChart(context.Background(), repo, "../elsewhere"); err == nil {
		t.Fatal("no error")
	}
}

func TestRenderChartRelativeRootWithAbsoluteSymlinkInside(t *testing.T) {
	useFakeHelm(t)
	repo := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")
	writeFile(t, filepath.Join(repo, "values.yaml"), "a: 1\n")
	if err := os.Symlink(filepath.Join(repo, "values.yaml"), filepath.Join(repo, "values-link.yaml")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	if _, err := RenderChart(context.Background(), ".", "."); err != nil {
		t.Fatal(err)
	}
}

func TestRenderChartUsesAShortReleaseNameForLongChartNames(t *testing.T) {
	for name, release := range map[string]string{
		strings.Repeat("a", 53): strings.Repeat("a", 53),
		strings.Repeat("a", 54): shortReleaseName,
	} {
		log := useFakeHelm(t)
		repo := writeChart(t, "apiVersion: v2\nname: "+name+"\nversion: 0.1.0\n")
		if _, err := RenderChart(context.Background(), repo, "."); err != nil {
			t.Fatal(err)
		}
		if got := calls(t, log); len(got) != 1 || !strings.HasPrefix(got[0], "template -- "+release+" ") {
			t.Errorf("%d characters: calls %v", len(name), got)
		}
	}
}

func TestRenderChartEndsOptionsBeforeTheReleaseName(t *testing.T) {
	log := useFakeHelm(t)
	repo := writeChart(t, "apiVersion: v2\nname: --output-dir=out\nversion: 0.1.0\n")
	if _, err := RenderChart(context.Background(), repo, "."); err != nil {
		t.Fatal(err)
	}
	got := calls(t, log)
	if len(got) != 1 || !strings.HasPrefix(got[0], "template -- --output-dir=out ") {
		t.Fatalf("calls: %v", got)
	}
}

func TestRenderChartWithTMPDIRInsideTheRepository(t *testing.T) {
	useFakeHelm(t)
	repo := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")
	tmp := filepath.Join(repo, "tmp")
	if err := os.Mkdir(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	if _, err := RenderChart(context.Background(), repo, "."); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Errorf("staging left %d entries in TMPDIR", len(entries))
	}
}

const chartLock = "dependencies:\n  - name: lib\n    version: 0.1.0\n    repository: %s\ndigest: sha256:0\ngenerated: \"2026-01-01T00:00:00Z\"\n"

func TestRenderChartChecksChartLockRepositories(t *testing.T) {
	useFakeHelm(t)
	for repository, refused := range map[string]bool{
		"file://../../../outside": true,
		"file:///etc/charts/lib":  true,
		"file://../lib":           false,
	} {
		repo := t.TempDir()
		writeFile(t, filepath.Join(repo, "charts/app/Chart.yaml"), fmt.Sprintf(appWithLib, "file://../lib"))
		writeFile(t, filepath.Join(repo, "charts/app/Chart.lock"), fmt.Sprintf(chartLock, repository))
		writeFile(t, filepath.Join(repo, "charts/lib/Chart.yaml"), "apiVersion: v2\nname: lib\nversion: 0.1.0\ntype: library\n")
		_, err := RenderChart(context.Background(), repo, "charts/app")
		if refused && (err == nil || !strings.Contains(err.Error(), "outside the repository") || !strings.Contains(err.Error(), "Chart.lock")) {
			t.Errorf("%s: got %v", repository, err)
		}
		if !refused && err != nil {
			t.Errorf("%s: %v", repository, err)
		}
	}
}

func TestRenderChartRefusesMalformedChartLock(t *testing.T) {
	useFakeHelm(t)
	repo := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")
	writeFile(t, filepath.Join(repo, "Chart.lock"), "dependencies: [\n")
	if _, err := RenderChart(context.Background(), repo, "."); err == nil || !strings.Contains(err.Error(), "Chart.lock") {
		t.Fatalf("got %v", err)
	}
}

func TestRenderChartLeavesOutOutsideSymlinksBesideTheChart(t *testing.T) {
	log := useFakeHelm(t)
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "deploy/charts/app/Chart.yaml"), "apiVersion: v2\nname: app\nversion: 0.1.0\n")
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".venv/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, ".venv/bin/python")); err != nil {
		t.Fatal(err)
	}
	if _, err := RenderChart(context.Background(), repo, "deploy/charts/app"); err != nil {
		t.Fatal(err)
	}
	if got := calls(t, log); len(got) != 1 {
		t.Fatalf("calls: %v", got)
	}
}

func TestRenderChartRefusesOutsideSymlinkInALocalDependency(t *testing.T) {
	useFakeHelm(t)
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "charts/app/Chart.yaml"), fmt.Sprintf(appWithLib, "file://../lib"))
	writeFile(t, filepath.Join(repo, "charts/lib/Chart.yaml"), "apiVersion: v2\nname: lib\nversion: 0.1.0\ntype: library\n")
	outside := filepath.Join(t.TempDir(), "secret.txt")
	writeFile(t, outside, "secret")
	if err := os.Symlink(outside, filepath.Join(repo, "charts/lib/files.txt")); err != nil {
		t.Fatal(err)
	}
	_, err := RenderChart(context.Background(), repo, "charts/app")
	if err == nil || !strings.Contains(err.Error(), "outside the repository") {
		t.Fatalf("got %v", err)
	}
}

func TestRenderChartHelmMissingKeepsTheLookupError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	chart := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")
	_, err := RenderChart(context.Background(), chart, ".")
	if !errors.Is(err, ErrHelmNotFound) || !strings.Contains(err.Error(), "executable file not found") {
		t.Errorf("want ErrHelmNotFound with the lookup error, got %v", err)
	}
}

func TestRenderChartRedactsURLsInHelmErrors(t *testing.T) {
	useFakeHelm(t)
	t.Setenv("HELM_FAIL", "Error: failed to fetch https://charts.example.com/lib-1.0.0.tgz?X-Signature=s3cr3t : 403 Forbidden")
	chart := writeChart(t, "apiVersion: v2\nname: plain\nversion: 0.1.0\n")
	_, err := RenderChart(context.Background(), chart, ".")
	if err == nil || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "https://charts.example.com/lib-1.0.0.tgz") {
		t.Errorf("want the URL without its query, got %v", err)
	}
}

func TestRenderChartRegistersHTTPRepositoriesInAPrivateConfig(t *testing.T) {
	log := useFakeHelm(t)
	chart := writeChart(t, "apiVersion: v2\nname: app\nversion: 0.1.0\ndependencies:\n"+
		"  - {name: a, version: 1.0.0, repository: https://charts.example.com/stable}\n"+
		"  - {name: b, version: 1.0.0, repository: https://charts.example.com/stable}\n"+
		"  - {name: c, version: 1.0.0, repository: oci://example.com/charts}\n")
	writeFile(t, filepath.Join(chart, "Chart.lock"), fmt.Sprintf(chartLock, "http://plain.example.com/charts"))
	repoConfig := filepath.Join(t.TempDir(), "user-repositories.yaml")
	t.Setenv("HELM_REPOSITORY_CONFIG", repoConfig)

	if _, err := RenderChart(context.Background(), chart, "."); err != nil {
		t.Fatal(err)
	}
	got := calls(t, log)
	if len(got) != 4 ||
		got[0] != "repo add dependency-0 https://charts.example.com/stable" ||
		got[1] != "repo add dependency-1 http://plain.example.com/charts" ||
		!strings.HasPrefix(got[2], "dependency build ") || !strings.HasPrefix(got[3], "template ") {
		t.Fatalf("calls: %v", got)
	}
	if _, err := os.Stat(repoConfig); err == nil {
		t.Error("the user's repository configuration was written to")
	}
}

func TestRenderChartRefusesOutsideSymlinkReachedThroughAnInsideDirectorySymlink(t *testing.T) {
	for name, chartYAML := range map[string]string{
		"in the chart":       "apiVersion: v2\nname: app\nversion: 0.1.0\n",
		"in a local library": fmt.Sprintf(appWithLib, "file://lib-link"),
	} {
		t.Run(name, func(t *testing.T) {
			useFakeHelm(t)
			repo := t.TempDir()
			writeFile(t, filepath.Join(repo, "charts/app/Chart.yaml"), chartYAML)
			writeFile(t, filepath.Join(repo, "charts/shared-lib/Chart.yaml"), "apiVersion: v2\nname: lib\nversion: 0.1.0\ntype: library\n")
			if err := os.Symlink("../shared-lib", filepath.Join(repo, "charts/app/lib-link")); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), "secret.txt")
			writeFile(t, outside, "secret")
			if err := os.Symlink(outside, filepath.Join(repo, "charts/shared-lib/file.txt")); err != nil {
				t.Fatal(err)
			}
			_, err := RenderChart(context.Background(), repo, "charts/app")
			if err == nil || !strings.Contains(err.Error(), "charts/shared-lib/file.txt resolves outside the repository") {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestRenderChartRefusesLegacyRequirementsFiles(t *testing.T) {
	for _, file := range []string{"requirements.yaml", "requirements.lock"} {
		t.Run(file, func(t *testing.T) {
			log := useFakeHelm(t)
			chart := writeChart(t, "apiVersion: v2\nname: app\nversion: 0.1.0\ndependencies:\n  - {name: lib, version: 1.0.0, repository: oci://example.com/charts}\n")
			writeFile(t, filepath.Join(chart, file), "dependencies:\n  - {name: outside, version: 1.0.0, repository: file:///outside}\n")
			_, err := RenderChart(context.Background(), chart, ".")
			if err == nil || !strings.Contains(err.Error(), file) || !strings.Contains(err.Error(), "Chart.yaml") {
				t.Fatalf("got %v", err)
			}
			if _, statErr := os.Stat(log); statErr == nil {
				t.Errorf("helm ran: %v", calls(t, log))
			}
		})
	}
}
