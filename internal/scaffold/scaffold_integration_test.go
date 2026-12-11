//go:build integration

package scaffold

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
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
	for _, doc := range decodeDocs(t, stdout.Bytes()) {
		docs[doc["kind"].(string)] = doc
	}
	return docs, nil
}

// decodeDocs returns the non-empty documents of a YAML stream and fails the
// test on any decode error other than the end of the stream.
func decodeDocs(t *testing.T, stream []byte) []map[string]any {
	t.Helper()
	var docs []map[string]any
	dec := yaml.NewDecoder(bytes.NewReader(stream))
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return docs
		}
		if err != nil {
			t.Fatalf("decode the rendered chart: %v", err)
		}
		if doc != nil {
			docs = append(docs, doc)
		}
	}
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
	raw = []byte(strings.Replace(string(raw), "version: 1.0.0-develop", "version: "+version, 1))
	if err := os.WriteFile(chartYAML, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(helm, "template", "rel", chart).Output()
	if err != nil {
		t.Fatal(err)
	}
	var got any
	for _, d := range decodeDocs(t, out) {
		if d["kind"] == "Deployment" {
			got = dig(d, "metadata", "labels", "helm.sh/chart")
		}
	}
	if want := "acme-ca-connector-1.0.0-" + strings.Repeat("a", 38); got != want {
		t.Errorf("helm.sh/chart=%v, want %q", got, want)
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
	if _, ok := mustRender(t, "existingSecret=connector-secret")["Secret"]; ok {
		t.Error("the chart creates a Secret")
	}
}

func TestChartResourcesRenderOnlyWhenSet(t *testing.T) {
	containers := dig(mustRender(t)["Deployment"], "spec", "template", "spec", "containers").([]any)
	if r := dig(containers[0], "resources"); r != nil {
		t.Errorf("default resources rendered: %v", r)
	}
	d := mustRender(t, "resources.requests.cpu=100m", "resources.limits.memory=512Mi")["Deployment"]
	containers = dig(d, "spec", "template", "spec", "containers").([]any)
	if cpu := dig(containers[0], "resources", "requests", "cpu"); cpu != "100m" {
		t.Errorf("requests.cpu %v", cpu)
	}
	if mem := dig(containers[0], "resources", "limits", "memory"); mem != "512Mi" {
		t.Errorf("limits.memory %v", mem)
	}
}

func TestChartNumericImageTag(t *testing.T) {
	for _, tag := range []string{"123", "0"} {
		d := mustRender(t, "image.tag="+tag)["Deployment"]
		containers := dig(d, "spec", "template", "spec", "containers").([]any)
		if img := dig(containers[0], "image"); img != "registry.example.com/acme-ca-connector:"+tag {
			t.Errorf("tag %s: image %v", tag, img)
		}
		if v := dig(d, "metadata", "labels", "app.kubernetes.io/version"); v != tag {
			t.Errorf("tag %s: version label %v", tag, v)
		}
	}
}

func TestChartMetadataValuesAreStrings(t *testing.T) {
	docs := mustRender(t, "podLabels.build=123", "commonLabels.tier=1", "commonAnnotations.example=true", "podAnnotations.count=2")
	for _, m := range []any{
		dig(docs["Deployment"], "metadata", "labels"),
		dig(docs["Deployment"], "metadata", "annotations"),
		dig(docs["Deployment"], "spec", "template", "metadata", "labels"),
		dig(docs["Deployment"], "spec", "template", "metadata", "annotations"),
		dig(docs["Service"], "metadata", "labels"),
		dig(docs["Service"], "metadata", "annotations"),
	} {
		for k, v := range m.(map[string]any) {
			if _, ok := v.(string); !ok {
				t.Errorf("%s=%v (%T) is not a string", k, v, v)
			}
		}
	}
}

func TestChartRefusesPortsWithALeadingZero(t *testing.T) {
	for _, set := range []string{"service.port=01234", "containerPort=08080"} {
		name := strings.SplitN(set, "=", 2)[0]
		if _, err := renderChart(t, set); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v", set, err)
		}
	}
	d := mustRender(t, "service.port=9000", "containerPort=9090")
	ports := dig(d["Service"], "spec", "ports").([]any)
	if dig(ports[0], "port") != 9000 {
		t.Errorf("service ports %v", ports)
	}
}

func TestChartServiceAccountTokenIsNotMountedByDefault(t *testing.T) {
	if got := dig(mustRender(t)["Deployment"], "spec", "template", "spec", "automountServiceAccountToken"); got != false {
		t.Errorf("default: %v", got)
	}
	if got := dig(mustRender(t, "automountServiceAccountToken=true")["Deployment"], "spec", "template", "spec", "automountServiceAccountToken"); got != true {
		t.Errorf("opted in: %v", got)
	}
}

func TestChartStartupProbeMatchesTheOperator(t *testing.T) {
	containers := dig(mustRender(t)["Deployment"], "spec", "template", "spec", "containers").([]any)
	probe := dig(containers[0], "startupProbe")
	if dig(probe, "periodSeconds") != 10 || dig(probe, "failureThreshold") != 45 || dig(probe, "httpGet", "path") != "/v2/health/liveness" {
		t.Errorf("startupProbe %v", probe)
	}
}

func TestChartNetworkPolicyAdmitsTheNamespaceByDefault(t *testing.T) {
	spec := dig(mustRender(t)["NetworkPolicy"], "spec")
	if types := dig(spec, "policyTypes"); !reflect.DeepEqual(types, []any{"Ingress"}) {
		t.Errorf("policyTypes %v", types)
	}
	ingress := dig(spec, "ingress").([]any)
	if from := dig(ingress[0], "from"); !reflect.DeepEqual(from, []any{map[string]any{"podSelector": map[string]any{}}}) {
		t.Errorf("from %v", from)
	}
	spec = dig(mustRender(t, "networkPolicy.egress[0].ports[0].port=53")["NetworkPolicy"], "spec")
	if types := dig(spec, "policyTypes"); !reflect.DeepEqual(types, []any{"Ingress", "Egress"}) {
		t.Errorf("with egress: policyTypes %v", types)
	}
	if _, ok := mustRender(t, "networkPolicy.enabled=false")["NetworkPolicy"]; ok {
		t.Error("disabled policy rendered")
	}
}

func TestChartNamesForADottedReleaseAreValid(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not installed")
	}
	dir := t.TempDir()
	if _, err := Write(dir, Params{ID: "acme-ca-connector"}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(helm, "template", "prod.eu", filepath.Join(dir, "deploy/charts/acme-ca-connector")).Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range decodeDocs(t, out) {
		if name, _ := dig(d, "metadata", "name").(string); strings.Contains(name, ".") {
			t.Errorf("%v is named %q, which Kubernetes refuses for a Service", d["kind"], name)
		}
	}
}
