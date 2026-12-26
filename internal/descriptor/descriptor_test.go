package descriptor

import (
	"go.yaml.in/yaml/v3"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readTestdata(t *testing.T, dir, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "descriptors", dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestValidDescriptorsPassSchema(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "descriptors", "valid", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no valid descriptors found: %v", err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			violations, err := ValidateSchema(readTestdata(t, "valid", filepath.Base(file)))
			if err != nil {
				t.Fatal(err)
			}
			if len(violations) != 0 {
				t.Fatalf("unexpected violations: %v", violations)
			}
		})
	}
}

func TestFutureFieldsAreAccepted(t *testing.T) {
	raw := readTestdata(t, "valid", "future.yaml")
	violations, err := ValidateSchema(raw)
	if err != nil || len(violations) != 0 {
		t.Fatalf("violations %v, err %v", violations, err)
	}
	d, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Spec.Capabilities.V2.Interfaces[1].Code; got != "quantumOracle" {
		t.Fatalf("capability code = %q", got)
	}
}

func TestInvalidDescriptors(t *testing.T) {
	tests := map[string]string{
		"missing-id.yaml":             "/metadata/id",
		"bad-lifecycle.yaml":          "/metadata/lifecycle",
		"no-deployment.yaml":          "/spec/deployment",
		"two-binds.yaml":              "/spec/deployment/kubernetes/parameters/0/bind",
		"bad-api-version.yaml":        "/apiVersion",
		"bad-basis.yaml":              "/spec/sizing/basis",
		"bad-sha256.yaml":             "/spec/deployment/external/artifacts/0/sha256",
		"config-key-without-key.yaml": "/spec/deployment/external/parameters/0/bind",
		"empty-operator-range.yaml":   "/spec/compatibility/operator",
		"empty-kubernetes-range.yaml": "/spec/compatibility/kubernetes",
		"chart-without-image.yaml":    "/spec/deployment/kubernetes",
		"chart-without-port.yaml":     "/spec/deployment/kubernetes",
	}
	for file, want := range tests {
		t.Run(file, func(t *testing.T) {
			violations, err := ValidateSchema(readTestdata(t, "invalid", file))
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range violations {
				if strings.Contains(v.Path, want) && v.Message != "" {
					return
				}
			}
			t.Fatalf("no violation at %q in %v", want, violations)
		})
	}
}

func TestParseReadsSizing(t *testing.T) {
	d, err := Parse(readTestdata(t, "valid", "example-authority-connector.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s := d.Spec.Sizing
	if s == nil || s.Replicas.HighAvailability == nil || *s.Replicas.HighAvailability != 2 {
		t.Fatalf("replicas = %+v", s)
	}
	if got := s.Containers[0].Requests["memory"]; got != "256Mi" {
		t.Fatalf("memory request = %q", got)
	}
	if s.Storage.Persistent != nil {
		t.Fatalf("persistent storage should be null, got %q", *s.Storage.Persistent)
	}
	k := d.Spec.Deployment.Kubernetes
	if k.Port != 8080 || k.Chart.Path != "deploy/charts/example-authority-connector" || k.Parameters[0].Bind.Env != "JAVA_OPTS" {
		t.Fatalf("kubernetes = %+v", k)
	}
}

func TestParseReadsExternalDeployment(t *testing.T) {
	d, err := Parse(readTestdata(t, "valid", "example-external-connector.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	e := d.Spec.Deployment.External
	if e.Port != 8443 || len(e.Requirements) != 2 || len(e.Parameters) != 4 {
		t.Fatalf("external = %+v", e)
	}
	if b := e.Parameters[0].Bind; b.ConfigKey == nil || b.ConfigKey.Key != "Target:Url" || b.ConfigKey.File != "settings.json" {
		t.Fatalf("configKey bind = %+v", b)
	}
	if b := e.Parameters[2].Bind; b.SecretStore == nil || b.SecretStore.Name != "example-external-connector/target-password" {
		t.Fatalf("secretStore bind = %+v", b)
	}
	a := e.Artifacts[0]
	if a.URL == "" || a.Arch != "amd64" || len(a.SHA256) != 64 || a.Signed == nil || !*a.Signed {
		t.Fatalf("artifact = %+v", a)
	}
}

func TestParseReadsExternalHost(t *testing.T) {
	d, err := Parse(readTestdata(t, "valid", "example-external-connector.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Spec.Deployment.Kubernetes != nil || d.Spec.Sizing.Host.OS != "windows" {
		t.Fatalf("spec = %+v", d.Spec)
	}
}

func TestNotYAMLIsAnError(t *testing.T) {
	raw := []byte("key: [unclosed")
	if _, err := Parse(raw); err == nil {
		t.Fatal("Parse accepted invalid YAML")
	}
	if _, err := ValidateSchema(raw); err == nil {
		t.Fatal("ValidateSchema accepted invalid YAML")
	}
}

func TestSizingTheCalculatorRejectsFailsSchema(t *testing.T) {
	valid := string(readTestdata(t, "valid", "example-authority-connector.yaml"))
	tests := []struct{ name, old, new, path string }{
		{"no basis", "    basis: measured", "", "/spec/sizing/basis"},
		{"zero minimum", "minimum: 1,", "minimum: 0,", "/spec/sizing/replicas/minimum"},
		{"empty container name", "- name: connector", `- name: ""`, "/spec/sizing/containers/0/name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := strings.Replace(valid, tt.old, tt.new, 1)
			if raw == valid {
				t.Fatalf("fixture has no %q", tt.old)
			}
			violations, err := ValidateSchema([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range violations {
				if v.Path == tt.path {
					return
				}
			}
			t.Fatalf("no violation at %q in %v", tt.path, violations)
		})
	}
}

func TestCheckDocuments(t *testing.T) {
	tests := map[string]string{
		"a: 1\n":            "",
		"---\na: 1\n":       "",
		"":                  "empty",
		"# comment only\n":  "empty",
		"a: 1\n---\nb: 2\n": "exactly one",
		"a: [\n":            "parse",
		"a: 1\n---\nb: [\n": "parse",
	}
	for raw, want := range tests {
		err := CheckDocuments([]byte(raw))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: got %v, want %q", raw, err, want)
		}
	}
}

func TestSchemaViolations(t *testing.T) {
	valid := string(readTestdata(t, "valid", "example-authority-connector.yaml"))
	tests := []struct{ name, old, new, path string }{
		{"env and image bind", "bind: { env: JAVA_OPTS }", "bind: { env: JAVA_OPTS, image: {} }", "/spec/deployment/kubernetes/parameters/0/bind"},
		{"env and incomplete secretRef bind", "bind: { env: JAVA_OPTS }", "bind: { env: JAVA_OPTS, secretRef: { name: connector-config } }", "/spec/deployment/kubernetes/parameters/0/bind"},
		{"empty bind", "bind: { env: JAVA_OPTS }", "bind: {}", "/spec/deployment/kubernetes/parameters/0/bind"},
		{"interface without version", "{ code: authority, version: v3, features: [certificateRegistration] }", "{ code: authority, features: [certificateRegistration] }", "/spec/capabilities/v2/interfaces/0/version"},
		{"slash in a quantity name", "limits: { memory: 512Mi }", "limits: { memory: 512Mi, example.com/device: true }", "/spec/sizing/containers/0/limits/example.com~1device"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := strings.Replace(valid, tt.old, tt.new, 1)
			if raw == valid {
				t.Fatalf("fixture has no %q", tt.old)
			}
			violations, err := ValidateSchema([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range violations {
				if v.Path == tt.path {
					return
				}
			}
			t.Fatalf("no violation at %q in %v", tt.path, violations)
		})
	}
}

func TestBindsRejectTheOtherModesKeysAndEmptyEnv(t *testing.T) {
	kubernetes := string(readTestdata(t, "valid", "example-authority-connector.yaml"))
	host := string(readTestdata(t, "valid", "example-external-connector.yaml"))
	tests := []struct{ name, src, old, new, path string }{
		{"kubernetes secretRef with configKey", kubernetes, "bind: { env: JAVA_OPTS }", "bind: { secretRef: { name: s, key: k }, configKey: { key: k } }", "/spec/deployment/kubernetes/parameters/0/bind"},
		{"kubernetes secretRef with secretStore", kubernetes, "bind: { env: JAVA_OPTS }", "bind: { secretRef: { name: s, key: k }, secretStore: { name: s } }", "/spec/deployment/kubernetes/parameters/0/bind"},
		{"kubernetes empty env", kubernetes, "bind: { env: JAVA_OPTS }", `bind: { env: "" }`, "/spec/deployment/kubernetes/parameters/0/bind/env"},
		{"host secretStore with secretRef", host, "bind: { secretStore: { name: example-external-connector/target-password } }", "bind: { secretStore: { name: s }, secretRef: { name: s, key: k } }", "/spec/deployment/external/parameters/2/bind"},
		{"host env with image", host, "bind: { env: EXAMPLE_LOG_LEVEL }", "bind: { env: EXAMPLE_LOG_LEVEL, image: { container: c } }", "/spec/deployment/external/parameters/1/bind"},
		{"host empty env", host, "bind: { env: EXAMPLE_LOG_LEVEL }", `bind: { env: "" }`, "/spec/deployment/external/parameters/1/bind/env"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := strings.Replace(tt.src, tt.old, tt.new, 1)
			if raw == tt.src {
				t.Fatalf("fixture has no %q", tt.old)
			}
			violations, err := ValidateSchema([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range violations {
				if v.Path == tt.path {
					return
				}
			}
			t.Fatalf("no violation at %q in %v", tt.path, violations)
		})
	}
	unknown := strings.Replace(host, "bind: { env: EXAMPLE_LOG_LEVEL }", "bind: { env: EXAMPLE_LOG_LEVEL, futureHint: x }", 1)
	if violations, err := ValidateSchema([]byte(unknown)); err != nil || len(violations) != 0 {
		t.Fatalf("an unknown bind field: %v %v", violations, err)
	}
}

func TestParameterDefaultThroughAMergeKeyCounts(t *testing.T) {
	for name, src := range map[string]string{
		"inline": "param:\n  name: p\n  type: string\n  <<: { default: null }\n  bind: { env: P }\n",
		"alias":  "base: &base { default: null }\nparam:\n  name: p\n  type: string\n  <<: *base\n  bind: { env: P }\n",
		"list":   "base: &base { default: x }\nparam:\n  name: p\n  type: string\n  <<: [*base]\n  bind: { env: P }\n",
	} {
		t.Run(name, func(t *testing.T) {
			var doc struct {
				Param Parameter `yaml:"param"`
			}
			if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
				t.Fatal(err)
			}
			if !doc.Param.HasDefault {
				t.Fatal("a default merged in through << is not seen")
			}
		})
	}
}

func TestParameterQuotedMergeKeyIsAPlainField(t *testing.T) {
	var p Parameter
	if err := yaml.Unmarshal([]byte("name: p\ntype: string\n\"<<\": { default: x }\nbind: { env: P }\n"), &p); err != nil {
		t.Fatal(err)
	}
	if p.HasDefault {
		t.Fatal("a quoted \"<<\" key was followed as a merge")
	}
}
