package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDEPLOY005ChartLibTemplates(t *testing.T) {
	const (
		plain     = "apiVersion: v2\nname: example-v2-connector\nversion: 0.1.0\n"
		dependent = plain + "dependencies:\n  - { name: chart-lib, version: 2.2.0, repository: oci://registry.example.com/charts }\n"
	)
	cases := []struct {
		name, chart, template string
		want                  []string
	}{
		{"without chart-lib", plain, `{{ define "chart-lib.connector.service" }}{{ end }}`, nil},
		{"uses chart-lib", dependent, `{{ include "chart-lib.connector" (list . "example.settings") }}{{ define "example.settings" }}{{ end }}`, nil},
		{"own workload", dependent, "kind: StatefulSet\n" + `{{ include "chart-lib.connector.metadata" . }}`, nil},
		{"similar name", dependent, `{{ define "chart-library.name" }}{{ end }}`, nil},
		{"in a comment", dependent, `{{- /* {{ define "chart-lib.connector" }} */ -}}`, nil},
		{"in a string", dependent, "{{ printf `{{ define \"chart-lib.connector\" }}` }}", nil},
		{"escaped name", dependent, `{{ define "chart-lib\u002econnector" }}{{ end }}`, []string{"chart-lib.connector"}},
		{"not a template", dependent, `{{ define "chart-lib.connector" }}`, nil},
		{"define", dependent, `{{- define "chart-lib.connector.service" -}}{{- end -}}`, []string{"chart-lib.connector.service"}},
		{"define in backquotes and block", dependent, "{{define `chart-lib.images.image`}}{{end}}" + `{{ block "chart-lib.connector" . }}{{ end }}`,
			[]string{"chart-lib.connector", "chart-lib.images.image"}},
		{"unreadable Chart.yaml", "dependencies: {", `{{ define "chart-lib.connector" }}{{ end }}`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
			chart := filepath.Join(ctx.Dir, "deploy/charts/example-v2")
			writeFile(t, filepath.Join(chart, "Chart.yaml"), c.chart)
			writeFile(t, filepath.Join(chart, "templates/sub/_overrides.tpl"), c.template)
			got := check(t, "DEPLOY-005", ctx)
			if len(got) != len(c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
			for i, f := range got {
				if f.Severity != Warning || f.Path != "deploy/charts/example-v2/templates/sub/_overrides.tpl" || !strings.Contains(f.Message, `"`+c.want[i]+`"`) {
					t.Errorf("finding %+v, want %s", f, c.want[i])
				}
			}
		})
	}
}

func TestDEPLOY005FollowsLinksInsideTheRepository(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	chart := filepath.Join(ctx.Dir, "deploy/charts/example-v2")
	outside := t.TempDir()
	writeFile(t, filepath.Join(chart, "Chart.yaml"), "dependencies: [{ name: chart-lib }]")
	if err := os.Mkdir(filepath.Join(chart, "templates"), 0o755); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	link := func(target, name string) {
		t.Helper()
		writeFile(t, target, `{{ define "chart-lib.connector" }}{{ end }}`)
		if err := os.Symlink(target, filepath.Join(chart, name)); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(ctx.Dir, "shared/_inside.tpl"), "templates/_inside.tpl")
	link(filepath.Join(outside, "_outside.tpl"), "templates/_outside.tpl")
	got := check(t, "DEPLOY-005", ctx)
	if len(got) != 1 || got[0].Path != "deploy/charts/example-v2/templates/_inside.tpl" {
		t.Errorf("linked templates: %v", got)
	}

	chartYAML := filepath.Join(chart, "Chart.yaml")
	if err := os.Rename(chartYAML, filepath.Join(outside, "Chart.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "Chart.yaml"), chartYAML); err != nil {
		t.Fatal(err)
	}
	if got := check(t, "DEPLOY-005", ctx); len(got) != 0 {
		t.Errorf("Chart.yaml out of the repository: %v", got)
	}
}

func TestDEPLOY005IsSilentWithoutAChart(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	ctx.Descriptor.Spec.Deployment.Kubernetes.Chart.Path = "deploy/charts/missing"
	if got := check(t, "DEPLOY-005", ctx); len(got) != 0 {
		t.Errorf("missing chart: %v", got)
	}
	ctx.Descriptor.Spec.Deployment.Kubernetes = nil
	if got := check(t, "DEPLOY-005", ctx); len(got) != 0 {
		t.Errorf("no Kubernetes deployment: %v", got)
	}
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
