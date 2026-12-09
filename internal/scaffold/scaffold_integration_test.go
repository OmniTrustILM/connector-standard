//go:build integration

package scaffold

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// renderChart writes a skeleton and renders its chart with helm and the given --set values.
func renderChart(t *testing.T, set ...string) (map[string]map[string]any, error) {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not installed")
	}
	dir := t.TempDir()
	if _, err := Write(dir, Params{ID: "acme-ca-connector"}); err != nil {
		t.Fatal(err)
	}
	args := []string{"template", "rel", filepath.Join(dir, "deploy/charts/acme-ca-connector")}
	for _, s := range set {
		args = append(args, "--set", s)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(helm, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, &helmError{stderr.String()}
	}
	docs := map[string]map[string]any{}
	dec := yaml.NewDecoder(&stdout)
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			break
		}
		if doc != nil {
			docs[doc["kind"].(string)] = doc
		}
	}
	return docs, nil
}

type helmError struct{ stderr string }

func (e *helmError) Error() string { return e.stderr }

func mustRender(t *testing.T, set ...string) map[string]map[string]any {
	t.Helper()
	docs, err := renderChart(t, set...)
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func TestChartSelectorLabelsWinOverExtraLabels(t *testing.T) {
	docs := mustRender(t, `podLabels.app\.kubernetes\.io/name=evil`, "podLabels.extra=yes", `commonLabels.app\.kubernetes\.io/instance=evil`, "commonLabels.team=a")
	d := docs["Deployment"]
	selector := dig(d, "spec", "selector", "matchLabels").(map[string]any)
	pod := dig(d, "spec", "template", "metadata", "labels").(map[string]any)
	for k, v := range selector {
		if pod[k] != v {
			t.Errorf("pod label %s=%v, selector wants %v", k, pod[k], v)
		}
	}
	if pod["extra"] != "yes" || pod["team"] != "a" {
		t.Errorf("extra labels missing: %v", pod)
	}
	if got := dig(docs["Service"], "metadata", "labels", "app.kubernetes.io/instance"); got != "rel" {
		t.Errorf("service instance label %v", got)
	}
}

// labelValue is what Kubernetes accepts as a label value.
var labelValue = regexp.MustCompile(`^(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])?$`)

func TestChartLabelValuesAreValid(t *testing.T) {
	for _, tag := range []string{strings.Repeat("v", 70), "_debug", "1.0.0_", strings.Repeat("v", 62) + "_x"} {
		t.Run(tag, func(t *testing.T) {
			d := mustRender(t, "image.tag="+tag)["Deployment"]
			for k, v := range dig(d, "metadata", "labels").(map[string]any) {
				if s, _ := v.(string); len(s) > 63 || !labelValue.MatchString(s) {
					t.Errorf("label %s=%q is not a valid label value", k, s)
				}
			}
			containers := dig(d, "spec", "template", "spec", "containers").([]any)
			if img := dig(containers[0], "image"); img != "registry.example.com/acme-ca-connector:"+tag {
				t.Errorf("image %v does not keep the full tag", img)
			}
		})
	}
}

func TestChartLabelForLongChartVersionIsValid(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not installed")
	}
	dir := t.TempDir()
	if _, err := Write(dir, Params{ID: "acme-ca-connector"}); err != nil {
		t.Fatal(err)
	}
	chart := filepath.Join(dir, "deploy/charts/acme-ca-connector")
	chartYAML := filepath.Join(chart, "Chart.yaml")
	raw, err := os.ReadFile(chartYAML)
	if err != nil {
		t.Fatal(err)
	}
	// "acme-ca-connector-" and this version put a dot at the 63rd character.
	version := "1.0.0-" + strings.Repeat("a", 38) + ".b"
	raw = []byte(strings.Replace(string(raw), "version: 0.1.0", "version: "+version, 1))
	if err := os.WriteFile(chartYAML, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(helm, "template", "rel", chart).Output()
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	for dec := yaml.NewDecoder(bytes.NewReader(out)); dec.Decode(&d) == nil; d = nil {
		if d["kind"] == "Deployment" {
			break
		}
	}
	got, _ := dig(d, "metadata", "labels", "helm.sh/chart").(string)
	if len(got) > 63 || !labelValue.MatchString(got) {
		t.Errorf("helm.sh/chart=%q is not a valid label value", got)
	}
}

func TestChartPodDisruptionBudget(t *testing.T) {
	cases := []struct {
		set       []string
		field     string
		want      any
		wantOther string
	}{
		{[]string{"podDisruptionBudget.enabled=true"}, "minAvailable", 1, "maxUnavailable"},
		{[]string{"podDisruptionBudget.enabled=true", "podDisruptionBudget.maxUnavailable=1"}, "maxUnavailable", 1, "minAvailable"},
		{[]string{"podDisruptionBudget.enabled=true", "podDisruptionBudget.maxUnavailable=0"}, "maxUnavailable", 0, "minAvailable"},
		{[]string{"podDisruptionBudget.enabled=true", "podDisruptionBudget.minAvailable=0"}, "minAvailable", 0, "maxUnavailable"},
	}
	for _, c := range cases {
		spec := dig(mustRender(t, c.set...)["PodDisruptionBudget"], "spec").(map[string]any)
		if spec[c.field] != c.want {
			t.Errorf("%v: %s=%v, want %v", c.set, c.field, spec[c.field], c.want)
		}
		if _, ok := spec[c.wantOther]; ok {
			t.Errorf("%v: %s is set too", c.set, c.wantOther)
		}
	}
	if _, ok := mustRender(t)["PodDisruptionBudget"]; ok {
		t.Error("a PodDisruptionBudget is rendered by default")
	}
	if _, err := renderChart(t, "podDisruptionBudget.enabled=true", "podDisruptionBudget.minAvailable=1", "podDisruptionBudget.maxUnavailable=1"); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("both set: %v", err)
	}
}

func TestChartNullPodAnnotationsRender(t *testing.T) {
	d := mustRender(t, "podAnnotations=null", "commonAnnotations=null")["Deployment"]
	if dig(d, "spec", "template", "metadata", "annotations") != nil {
		t.Error("annotations rendered from null values")
	}
}

func TestChartExistingSecretIsOnlyReferenced(t *testing.T) {
	d := mustRender(t, "existingSecret=connector-secret")["Deployment"]
	containers := dig(d, "spec", "template", "spec", "containers").([]any)
	envFrom := dig(containers[0], "envFrom").([]any)
	if len(envFrom) != 1 || dig(envFrom[0], "secretRef", "name") != "connector-secret" {
		t.Errorf("envFrom %v", envFrom)
	}
	if _, ok := mustRender(t)["Secret"]; ok {
		t.Error("the chart creates a Secret")
	}
}
