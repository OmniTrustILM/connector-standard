//go:build integration

package scaffold

import (
	"bytes"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"go.yaml.in/yaml/v3"
)

const testID = "acme-ca-connector"

// writeChart writes a skeleton and returns the path of its chart with the
// dependencies built, which needs access to the registry of chart-lib.
func writeChart(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	dir := t.TempDir()
	if _, err := Write(dir, Params{ID: testID}); err != nil {
		t.Fatal(err)
	}
	chart := filepath.Join(dir, "deploy/charts", testID)
	helm(t, "dependency", "build", chart)
	return chart
}

func helm(t *testing.T, args ...string) []byte {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("helm", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("helm %v: %v\n%s%s", args, err, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

// renderObjects returns the objects of the chart by kind.
func renderObjects(t *testing.T, chart string, set ...string) map[string]map[string]any {
	t.Helper()
	args := []string{"template", "rel", chart}
	for _, s := range set {
		args = append(args, "--set", s)
	}
	docs := map[string]map[string]any{}
	dec := yaml.NewDecoder(bytes.NewReader(helm(t, args...)))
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
			docs[doc["kind"].(string)] = doc
		}
	}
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

func TestChart(t *testing.T) {
	chart := writeChart(t)

	t.Run("lints", func(t *testing.T) {
		helm(t, "lint", "--strict", chart)
	})

	t.Run("renders the defaults", func(t *testing.T) {
		docs := renderObjects(t, chart)
		for _, kind := range []string{"NetworkPolicy", "PodDisruptionBudget", "Secret", "ServiceMonitor", "Job"} {
			if _, ok := docs[kind]; ok {
				t.Errorf("a %s is rendered by default", kind)
			}
		}
		pod := dig(docs["Deployment"], "spec", "template", "spec")
		if got := dig(pod, "automountServiceAccountToken"); got != false {
			t.Errorf("automountServiceAccountToken %v", got)
		}
		if got := dig(pod, "terminationGracePeriodSeconds"); got != 40 {
			t.Errorf("terminationGracePeriodSeconds %v", got)
		}
		connector := dig(pod, "containers").([]any)[0]
		if got := dig(connector, "image"); got != "registry.example.com/"+testID+":1.0.0" {
			t.Errorf("image %v", got)
		}
		if got := dig(connector, "resources"); got != nil {
			t.Errorf("default resources %v", got)
		}
		wantEnv := []any{map[string]any{"name": "PORT", "value": "8080"}, map[string]any{"name": "LOG_LEVEL", "value": "INFO"}}
		if got := dig(connector, "env"); !reflect.DeepEqual(got, wantEnv) {
			t.Errorf("env %v", got)
		}
	})

	t.Run("renders what the values enable", func(t *testing.T) {
		docs := renderObjects(t, chart, "networkPolicy.enabled=true", "networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.team=a",
			"lifecycle.podDisruptionBudget.enabled=true", "metrics.enabled=true", "metrics.serviceMonitor.enabled=true",
			"trusted.certificates=pem", "registration.platformUrl=http://core/api", "registration.name=Acme")
		for _, kind := range []string{"NetworkPolicy", "PodDisruptionBudget", "Secret", "ServiceMonitor", "Job"} {
			if _, ok := docs[kind]; !ok {
				t.Errorf("no %s", kind)
			}
		}
		from := dig(dig(docs["NetworkPolicy"], "spec", "ingress").([]any)[0], "from")
		want := []any{
			map[string]any{"podSelector": map[string]any{}},
			map[string]any{"namespaceSelector": map[string]any{"matchLabels": map[string]any{"team": "a"}}},
		}
		if !reflect.DeepEqual(from, want) {
			t.Errorf("ingress from %v, want %v", from, want)
		}
	})
}
