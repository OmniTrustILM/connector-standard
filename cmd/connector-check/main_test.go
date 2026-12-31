package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
	"github.com/OmniTrustILM/connector-standard/internal/projection"
	"github.com/OmniTrustILM/connector-standard/internal/rules"
)

const minimalRepo = "../../testdata/repos/minimal"

func runCmd(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func copyRepo(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	return dst
}

func infoServer(t *testing.T, v2File string) *httptest.Server {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("../../testdata/info", v2File))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/info" {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckCleanRepoExitsZero(t *testing.T) {
	code, out, errOut := runCmd(t, "check", "--no-render", minimalRepo)
	if code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if !strings.Contains(out, "0 errors, 0 warnings") {
		t.Fatalf("no summary: %s", out)
	}
}

func TestCheckFindingsExitOne(t *testing.T) {
	dir := copyRepo(t, minimalRepo)
	os.Remove(filepath.Join(dir, "README.md"))
	code, out, _ := runCmd(t, "check", "--no-render", dir)
	if code != 1 || !strings.Contains(out, "LAYOUT-002") {
		t.Fatalf("exit %d, output: %s", code, out)
	}
}

func TestCheckMissingDescriptorIsAFindingNotUsageError(t *testing.T) {
	code, out, _ := runCmd(t, "check", "--no-render", t.TempDir())
	if code != 1 || !strings.Contains(out, "LAYOUT-001") {
		t.Fatalf("exit %d, output: %s", code, out)
	}
}

func TestCheckWarningsOnlyExitZero(t *testing.T) {
	dir := copyRepo(t, minimalRepo)
	path := filepath.Join(dir, "connector.yaml")
	raw, _ := os.ReadFile(path)
	raw = []byte(strings.Replace(string(raw), "lifecycle: preview", "lifecycle: deprecated", 1))
	os.WriteFile(path, raw, 0o644)
	code, out, _ := runCmd(t, "check", "--no-render", dir)
	if code != 0 || !strings.Contains(out, "warning DESC-003") {
		t.Fatalf("exit %d, output: %s", code, out)
	}
}

func TestCheckUnknownRulesVersionExitsTwo(t *testing.T) {
	for _, v := range []string{"9.9.9", "not-a-version", "0.9.0", "1.0.0-rc.1"} {
		code, _, errOut := runCmd(t, "check", "--rules", v, "--no-render", minimalRepo)
		if code != 2 || errOut == "" {
			t.Fatalf("%s: exit %d, stderr %q", v, code, errOut)
		}
	}
}

func TestCheckMissingDirExitsTwo(t *testing.T) {
	code, _, errOut := runCmd(t, "check", "--no-render", filepath.Join(t.TempDir(), "nope"))
	if code != 2 || errOut == "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestCheckJSONIsParseable(t *testing.T) {
	dir := copyRepo(t, minimalRepo)
	os.Remove(filepath.Join(dir, "README.md"))
	_, out, _ := runCmd(t, "check", "--no-render", "--format", "json", dir)
	var got struct {
		RulesVersion string `json:"rulesVersion"`
		Findings     []struct{ Rule, Severity string }
		Errors       int
		Warnings     int
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	errs := 0
	for _, f := range got.Findings {
		if f.Severity == "error" {
			errs++
		}
	}
	if got.RulesVersion != rules.Latest || errs == 0 || got.Errors != errs {
		t.Fatalf("unexpected: %+v", got)
	}
}

func TestCheckURLRunsProjectionRules(t *testing.T) {
	srv := infoServer(t, "example-v2-connector-v2.json")
	code, out, _ := runCmd(t, "check", "--no-render", "--url", srv.URL, minimalRepo)
	if code != 1 || !strings.Contains(out, "PROJ-001") || !strings.Contains(out, "PROJ-002") {
		t.Fatalf("exit %d, output: %s", code, out)
	}
}

func TestProbeFailureHidesURLCredentials(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	u := strings.Replace(srv.URL, "http://", "http://user:s3cr3t@", 1)
	for _, args := range [][]string{{"check", "--no-render", "--url", u, minimalRepo}, {"project", "--url", u}} {
		code, _, errOut := runCmd(t, args...)
		if code != 2 || strings.Contains(errOut, "s3cr3t") || !strings.Contains(errOut, "REDACTED@") {
			t.Fatalf("%s: exit %d, stderr %q", args[0], code, errOut)
		}
	}
}

func TestRenderChartCancelledIsAToolError(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "helm"), []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	dir := chartRepo(t)
	raw, err := os.ReadFile(filepath.Join(dir, "connector.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, finding, err := renderChart(ctx, dir, raw)
	if finding != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("finding %v, err %v", finding, err)
	}
}

func TestCheckURLProbeFailureExitsTwo(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	code, _, errOut := runCmd(t, "check", "--no-render", "--url", srv.URL, minimalRepo)
	if code != 2 || errOut == "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

// chartRepo returns a copy of the minimal repository that declares a chart.
func chartRepo(t *testing.T) string {
	t.Helper()
	dir := copyRepo(t, minimalRepo)
	path := filepath.Join(dir, "connector.yaml")
	raw, _ := os.ReadFile(path)
	raw = []byte(strings.Replace(string(raw), "      port: 8080", "      port: 8080\n      chart: { name: minimal, path: chart }", 1))
	os.WriteFile(path, raw, 0o644)
	if err := os.CopyFS(filepath.Join(dir, "chart"), os.DirFS("../../testdata/charts/minimal")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCheckRenderWithoutHelmExitsTwo(t *testing.T) {
	dir := chartRepo(t)
	t.Setenv("PATH", t.TempDir())
	code, _, errOut := runCmd(t, "check", dir)
	if code != 2 || !strings.Contains(errOut, "helm") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if code, out, errOut := runCmd(t, "check", "--no-render", dir); code != 0 {
		t.Fatalf("--no-render: exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
}

func TestCheckChartOutsideRepoIsNotRendered(t *testing.T) {
	dir := copyRepo(t, minimalRepo)
	path := filepath.Join(dir, "connector.yaml")
	raw, _ := os.ReadFile(path)
	raw = []byte(strings.Replace(string(raw), "      port: 8080", "      port: 8080\n      chart: { name: minimal, path: ../outside }", 1))
	os.WriteFile(path, raw, 0o644)
	t.Setenv("PATH", t.TempDir())
	code, out, _ := runCmd(t, "check", dir)
	if code != 1 || !strings.Contains(out, "DEPLOY-001") {
		t.Fatalf("exit %d, output: %s", code, out)
	}
}

func TestCheckChartYAMLSymlinkOutsideRepoIsNotRendered(t *testing.T) {
	dir := copyRepo(t, minimalRepo)
	path := filepath.Join(dir, "connector.yaml")
	raw, _ := os.ReadFile(path)
	raw = []byte(strings.Replace(string(raw), "      port: 8080", "      port: 8080\n      chart: { name: minimal, path: chart }", 1))
	os.WriteFile(path, raw, 0o644)
	if err := os.CopyFS(filepath.Join(dir, "chart"), os.DirFS("../../testdata/charts/minimal")); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "Chart.yaml")
	if err := os.Rename(filepath.Join(dir, "chart", "Chart.yaml"), outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "chart", "Chart.yaml")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{{"check", dir}, {"check", "--no-render", dir}} {
		code, out, errOut := runCmd(t, args...)
		if code != 1 || !strings.Contains(out, "DEPLOY-001") || !strings.Contains(out, "inside the repository") {
			t.Errorf("%v: exit %d, output: %s, stderr: %s", args, code, out, errOut)
		}
	}
}

func TestProjectPrintsCapabilities(t *testing.T) {
	srv := infoServer(t, "example-v2-connector-v2.json")
	code, out, errOut := runCmd(t, "project", "--url", srv.URL)
	if code != 0 || !strings.HasPrefix(out, "capabilities:\n") || !strings.Contains(out, "v2:") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestProjectWriteUpdatesFile(t *testing.T) {
	v1, err := os.ReadFile("../../testdata/info/example-authority-connector-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1" {
			http.NotFound(w, r)
			return
		}
		w.Write(v1)
	}))
	defer srv.Close()

	dir := copyRepo(t, minimalRepo)
	path := filepath.Join(dir, "connector.yaml")
	before, _ := os.ReadFile(path)
	if code, out, _ := runCmd(t, "check", "--no-render", "--url", srv.URL, dir); code != 1 || !strings.Contains(out, "PROJ-001") {
		t.Fatalf("the fixture must disagree with the probe first: exit %d", code)
	}

	code, _, errOut := runCmd(t, "project", "--url", srv.URL, "--write", dir)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	after, _ := os.ReadFile(path)
	if bytes.Equal(before, after) {
		t.Fatal("--write left the descriptor unchanged")
	}

	probed, _, _, err := projection.Probe(context.Background(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := descriptor.Parse(after)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := projection.Normalize(d.Spec.Capabilities), projection.Normalize(probed); !reflect.DeepEqual(got, want) {
		t.Fatalf("written capabilities %+v, probed %+v", got, want)
	}
	if d.Spec.Capabilities.V1 == nil {
		t.Fatal("the probed v1 groups were not written")
	}
	_, out, _ := runCmd(t, "check", "--no-render", "--url", srv.URL, dir)
	if strings.Contains(out, "PROJ-001") {
		t.Fatalf("PROJ-001 after --write: %s", out)
	}
}

// v1OnlyServer answers /v1 with an authority connector and /v2/info with v2Status.
func v1OnlyServer(t *testing.T, v2Status int) *httptest.Server {
	t.Helper()
	v1, err := os.ReadFile("../../testdata/info/example-authority-connector-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1" {
			w.Write(v1)
			return
		}
		w.WriteHeader(v2Status)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProjectAndCheckWarnWhenV2FailsAfterV1(t *testing.T) {
	srv := v1OnlyServer(t, http.StatusInternalServerError)
	code, out, errOut := runCmd(t, "project", "--url", srv.URL)
	if code != 0 || !strings.Contains(out, "functionGroups") || !strings.Contains(errOut, "warning") || !strings.Contains(errOut, "500") {
		t.Fatalf("project: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, _, errOut = runCmd(t, "check", "--no-render", "--url", srv.URL, minimalRepo)
	if code == exitUsage || !strings.Contains(errOut, "warning") || !strings.Contains(errOut, "500") {
		t.Fatalf("check: exit %d, stderr %q", code, errOut)
	}
}

func TestCheckUnknownRulesVersionDoesNotProbe(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	code, _, errOut := runCmd(t, "check", "--rules", "9.9.9", "--url", srv.URL, minimalRepo)
	if code != 2 || !strings.Contains(errOut, "rules version") || strings.Contains(errOut, "probe") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestProjectWriteWithoutDescriptorExitsTwo(t *testing.T) {
	srv := infoServer(t, "example-v2-connector-v2.json")
	code, _, errOut := runCmd(t, "project", "--url", srv.URL, "--write", t.TempDir())
	if code != 2 || errOut == "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestProjectUnreachableExitsTwo(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	code, _, errOut := runCmd(t, "project", "--url", srv.URL)
	if code != 2 || errOut == "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestProjectRequiresURL(t *testing.T) {
	if code, _, _ := runCmd(t, "project"); code != 2 {
		t.Fatalf("exit %d", code)
	}
}

func TestRulesListsEveryRule(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		code, out, _ := runCmd(t, "rules", "--format", format)
		if code != 0 {
			t.Fatalf("%s: exit %d", format, code)
		}
		for _, r := range rules.All() {
			if !strings.Contains(out, r.ID) {
				t.Errorf("%s: missing %s", format, r.ID)
			}
		}
	}
}

func TestNoArgumentsPrintsUsage(t *testing.T) {
	code, _, errOut := runCmd(t)
	if code != 2 || !strings.Contains(errOut, "usage") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestUsageErrors(t *testing.T) {
	cases := [][]string{
		{"bogus"},
		{"check"},
		{"check", "a", "b"},
		{"check", "--format", "xml", minimalRepo},
		{"check", "--nope", minimalRepo},
		{"rules", "--format", "xml"},
		{"rules", "extra"},
	}
	for _, args := range cases {
		if code, _, errOut := runCmd(t, args...); code != 2 || errOut == "" {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
}

func TestCheckEmptyOrMultiDocumentDescriptorFails(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(minimalRepo, "connector.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"empty":         {},
		"two documents": append(raw, []byte("---\nkind: Other\n")...),
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyRepo(t, minimalRepo)
			if err := os.WriteFile(filepath.Join(dir, "connector.yaml"), content, 0o644); err != nil {
				t.Fatal(err)
			}
			code, out, _ := runCmd(t, "check", "--no-render", dir)
			if code != 1 || !strings.Contains(out, "DESC-001") || strings.Contains(out, "LAYOUT-001") {
				t.Fatalf("exit %d, output: %s", code, out)
			}
		})
	}
}

func TestCheckMissingDescriptorReportsOnlyLayout(t *testing.T) {
	_, out, _ := runCmd(t, "check", "--no-render", t.TempDir())
	if strings.Contains(out, "DESC-001") {
		t.Fatalf("a missing descriptor must not be a DESC-001 finding: %s", out)
	}
}

func TestCheckRootDescriptorMustBeRegularFile(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "connector.yaml")
	raw, _ := os.ReadFile(filepath.Join(minimalRepo, "connector.yaml"))
	if err := os.WriteFile(outside, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	link := copyRepo(t, minimalRepo)
	os.Remove(filepath.Join(link, "connector.yaml"))
	if err := os.Symlink(outside, filepath.Join(link, "connector.yaml")); err != nil {
		t.Fatal(err)
	}
	dir := copyRepo(t, minimalRepo)
	os.Remove(filepath.Join(dir, "connector.yaml"))
	if err := os.Mkdir(filepath.Join(dir, "connector.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{link, dir} {
		code, _, errOut := runCmd(t, "check", "--no-render", repo)
		if code != 2 || !strings.Contains(errOut, "regular file") {
			t.Errorf("%s: exit %d, stderr %q", repo, code, errOut)
		}
	}
}

// initRepo runs init with id into a new directory and returns it.
func initRepo(t *testing.T, id string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	code, out, errOut := runCmd(t, "init", "--id", id, "--name", "Acme CA Connector", dir)
	if code != 0 {
		t.Fatalf("init: exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	return dir
}

func TestInitWritesARepositoryThatPassesCheck(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	code, out, errOut := runCmd(t, "init", "--id", "acme-ca-connector", dir)
	if code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	for _, want := range []string{"connector.yaml", "deploy/charts/acme-ca-connector/Chart.yaml", "project --url <base url> --write " + dir, "check " + dir} {
		if !strings.Contains(out, want) {
			t.Errorf("output does not mention %q:\n%s", want, out)
		}
	}
	code, out, errOut = runCmd(t, "check", "--no-render", dir)
	requireOnlyPlaceholderWarnings(t, code, out, errOut)
}

// requireOnlyPlaceholderWarnings fails unless check passed and warned about
// nothing but what init leaves to fill in.
func requireOnlyPlaceholderWarnings(t *testing.T, code int, out, errOut string) {
	t.Helper()
	warnings := strings.Count(out, "warning ")
	if code != 0 || !strings.Contains(out, "0 errors") || warnings == 0 || warnings != strings.Count(out, "warning LAYOUT-003 ") {
		t.Fatalf("check: exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
}

func TestInitCapabilitiesCanBeProjected(t *testing.T) {
	dir := initRepo(t, "acme-ca-connector")
	srv := infoServer(t, "example-v2-connector-v2.json")
	if code, _, errOut := runCmd(t, "project", "--url", srv.URL, "--write", dir); code != 0 {
		t.Fatalf("project: exit %d, stderr %q", code, errOut)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "connector.yaml"))
	d, err := descriptor.Parse(raw)
	if err != nil || d.Spec.Capabilities.V2 == nil {
		t.Fatalf("capabilities not written: %v\n%s", err, raw)
	}
	if code, out, _ := runCmd(t, "check", "--no-render", dir); code != 0 {
		t.Fatalf("check after project: exit %d\n%s", code, out)
	}
}

func TestInitConflictExitsTwo(t *testing.T) {
	dir := initRepo(t, "acme-ca-connector")
	code, out, errOut := runCmd(t, "init", "--id", "acme-ca-connector", dir)
	if code != 2 || out != "" || !strings.Contains(errOut, "connector.yaml") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestInitUsageErrors(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", dir},
		{"init", "--id", "acme"},
		{"init", "--id", "acme", dir, "extra"},
		{"init", "--id", "Not-Valid", dir},
		{"init", "--id", "acme.ca", dir},
		{"init", "--id", strings.Repeat("a", 54), dir},
		{"init", "--nope", dir},
	} {
		if code, _, errOut := runCmd(t, args...); code != 2 || errOut == "" {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("usage errors wrote %d entries", len(entries))
	}
}

func TestInitIDsThatLookLikeOtherTypesPassCheck(t *testing.T) {
	for _, id := range []string{"null", "true"} {
		dir := initRepo(t, id)
		if code, out, errOut := runCmd(t, "check", "--no-render", dir); code != 0 {
			t.Errorf("%s: exit %d\nstdout: %s\nstderr: %s", id, code, out, errOut)
		}
	}
}

func TestInitNestedDescriptorExitsTwo(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "legacy"), 0o755)
	os.WriteFile(filepath.Join(dir, "legacy", "connector.yaml"), []byte("x"), 0o644)
	code, _, errOut := runCmd(t, "init", "--id", "acme-ca-connector", dir)
	if code != 2 || !strings.Contains(errOut, "legacy/connector.yaml") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestInitQuotesTheDirectoryInNextSteps(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new connector's repo")
	code, out, _ := runCmd(t, "init", "--id", "acme-ca-connector", dir)
	want := "check '" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
	if code != 0 || !strings.Contains(out, want) {
		t.Fatalf("exit %d, output does not hold %q:\n%s", code, want, out)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/repo":     "/repo",
		"./a-b_c.d": "./a-b_c.d",
		"my repo":   "'my repo'",
		"it's":      `'it'\''s'`,
		"$HOME/x":   "'$HOME/x'",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}
