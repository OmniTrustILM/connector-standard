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

func expect(t *testing.T, name string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s is %v, want %v", name, got, want)
	}
}

// expectOptional checks whether the objects that a value enables are rendered.
func expectOptional(t *testing.T, docs map[string]map[string]any, want bool) {
	t.Helper()
	for _, kind := range []string{"NetworkPolicy", "PodDisruptionBudget", "Secret", "ServiceMonitor", "Job"} {
		_, got := docs[kind]
		expect(t, kind+" rendered", got, want)
	}
}

func TestChart(t *testing.T) {
	chart := writeChart(t)

	t.Run("lints", func(t *testing.T) {
		helm(t, "lint", "--strict", chart)
	})

	t.Run("renders the defaults", func(t *testing.T) {
		docs := renderObjects(t, chart)
		expectOptional(t, docs, false)
		expect(t, "strategy", dig(docs["Deployment"], "spec", "strategy"), map[string]any{"type": "Recreate"})
		pod := dig(docs["Deployment"], "spec", "template", "spec")
		expect(t, "automountServiceAccountToken", dig(pod, "automountServiceAccountToken"), false)
		expect(t, "terminationGracePeriodSeconds", dig(pod, "terminationGracePeriodSeconds"), 40)
		connector := dig(pod, "containers").([]any)[0]
		expect(t, "image", dig(connector, "image"), "registry.example.com/"+testID+":1.0.0")
		expect(t, "resources", dig(connector, "resources"), nil)
		expect(t, "env", dig(connector, "env"), []any{
			map[string]any{"name": "PORT", "value": "8080"},
			map[string]any{"name": "LOG_LEVEL", "value": "INFO"},
		})
	})

	t.Run("renders what the values enable", func(t *testing.T) {
		docs := renderObjects(t, chart, "networkPolicy.enabled=true", "networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.team=a",
			"lifecycle.podDisruptionBudget.enabled=true", "metrics.enabled=true", "metrics.serviceMonitor.enabled=true",
			"trusted.certificates=pem", "registration.platformUrl=http://core/api", "registration.name=Acme")
		expectOptional(t, docs, true)
		expect(t, "ingress from", dig(dig(docs["NetworkPolicy"], "spec", "ingress").([]any)[0], "from"), []any{
			map[string]any{"podSelector": map[string]any{}},
			map[string]any{"namespaceSelector": map[string]any{"matchLabels": map[string]any{"team": "a"}}},
		})
	})
}
