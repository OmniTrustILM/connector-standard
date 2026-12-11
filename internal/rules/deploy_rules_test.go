package rules

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/deploy"
	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

const exampleV2Image = "hub.omnitrustregistry.com/ilm/example-v2-connector"

// deployContext builds a context for a descriptor with a chart and an operator
// manifest; sizing is the YAML of the container list.
func deployContext(t *testing.T, chartName, image string, port int, sizing string) *Context {
	t.Helper()
	dir := t.TempDir()
	write := func(rel string, content []byte) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, rel), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("deploy/charts/example-v2/Chart.yaml", []byte("apiVersion: v2\nname: example-v2-connector\nversion: 0.1.0\n"))
	manifest, err := os.ReadFile("../../testdata/manifests/example-v2-connector.yaml")
	if err != nil {
		t.Fatal(err)
	}
	write("deploy/operator/example-v2.connector.yaml", manifest)

	raw := `apiVersion: catalog.otilm.com/v1
kind: Connector
metadata:
  id: example-v2-connector
spec:
  sizing:
    basis: measured
    replicas: { minimum: 1 }
    containers:
` + sizing + `
  deployment:
    kubernetes:
      image: ` + image + `
      port: ` + strconv.Itoa(port) + `
      chart: { name: ` + chartName + `, path: deploy/charts/example-v2 }
      operator: { manifest: deploy/operator/example-v2.connector.yaml }
`
	d, err := descriptor.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return &Context{Dir: dir, Raw: []byte(raw), Descriptor: d}
}

const sizingMatching = `      - name: connector
        requests: { cpu: 100m, memory: 128Mi }
        limits: { memory: 256Mi }`

func renderedExampleV2(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../testdata/rendered/example-v2-connector.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDeployRulesPassForExampleV2(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	ctx.Rendered = renderedExampleV2(t)
	for _, id := range []string{"DEPLOY-001", "DEPLOY-002", "DEPLOY-003", "DEPLOY-004"} {
		if got := check(t, id, ctx); len(got) != 0 {
			t.Errorf("%s: %v", id, got)
		}
	}
}

func TestDEPLOY001ChartNameMismatch(t *testing.T) {
	ctx := deployContext(t, "other-name", exampleV2Image, 8080, sizingMatching)
	got := check(t, "DEPLOY-001", ctx)
	if len(got) != 1 || got[0].Path != "/spec/deployment/kubernetes/chart/name" ||
		!strings.Contains(got[0].Message, "example-v2-connector") || !strings.Contains(got[0].Message, "other-name") {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY001ChartMissing(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	if err := os.Remove(filepath.Join(ctx.Dir, "deploy/charts/example-v2/Chart.yaml")); err != nil {
		t.Fatal(err)
	}
	got := check(t, "DEPLOY-001", ctx)
	if len(got) != 1 || got[0].Path != "/spec/deployment/kubernetes/chart/path" {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY001PathEscapingTheRepository(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	ctx.Descriptor.Spec.Deployment.Kubernetes.Chart.Path = "../outside"
	got := check(t, "DEPLOY-001", ctx)
	if len(got) != 1 || got[0].Path != "/spec/deployment/kubernetes/chart/path" {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY002ManifestImageMismatch(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", "hub.omnitrustregistry.com/ilm/other", 8080, sizingMatching)
	got := check(t, "DEPLOY-002", ctx)
	if len(got) != 1 || got[0].Path != "/spec/deployment/kubernetes/operator/manifest" ||
		!strings.Contains(got[0].Message, "hub.omnitrustregistry.com/ilm/other") || !strings.Contains(got[0].Message, exampleV2Image) {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY002ManifestPortMismatch(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 9090, sizingMatching)
	got := check(t, "DEPLOY-002", ctx)
	if len(got) != 1 || !strings.Contains(got[0].Message, "9090") || !strings.Contains(got[0].Message, "8080") {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY002ManifestMissingOrWrongKind(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	manifest := filepath.Join(ctx.Dir, "deploy/operator/example-v2.connector.yaml")
	if err := os.WriteFile(manifest, []byte("apiVersion: v1\nkind: ConfigMap\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := check(t, "DEPLOY-002", ctx); len(got) != 1 {
		t.Errorf("wrong kind: %v", got)
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if got := check(t, "DEPLOY-002", ctx); len(got) != 1 {
		t.Errorf("missing: %v", got)
	}
}

func TestDEPLOY003ChartPortMismatch(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 9090, sizingMatching)
	ctx.Rendered = renderedExampleV2(t)
	got := check(t, "DEPLOY-003", ctx)
	if len(got) != 1 || !strings.Contains(got[0].Message, "9090") {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY003ChartImageMismatch(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", "hub.omnitrustregistry.com/ilm/other", 8080, sizingMatching)
	ctx.Rendered = renderedExampleV2(t)
	if got := check(t, "DEPLOY-003", ctx); len(got) != 1 || !strings.Contains(got[0].Message, "image") {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY003NotRenderedReportsNothing(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", "hub.omnitrustregistry.com/ilm/other", 9090, sizingMatching)
	for _, id := range []string{"DEPLOY-003", "DEPLOY-004"} {
		if got := check(t, id, ctx); len(got) != 0 {
			t.Errorf("%s without a render: %v", id, got)
		}
	}
}

func TestDEPLOY003RenderWithoutWorkload(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	ctx.Rendered = []byte("apiVersion: v1\nkind: Service\nmetadata:\n  name: x\n")
	if got := check(t, "DEPLOY-003", ctx); len(got) != 1 {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY004EqualPasses(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	ctx.Rendered = renderedExampleV2(t)
	if got := check(t, "DEPLOY-004", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY004DifferentFails(t *testing.T) {
	sizing := `      - name: connector
        requests: { cpu: 100m, memory: 256Mi }
        limits: { memory: 256Mi }`
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizing)
	ctx.Rendered = renderedExampleV2(t)
	got := check(t, "DEPLOY-004", ctx)
	if len(got) != 1 || got[0].Path != "/spec/sizing/containers/0/requests/memory" ||
		!strings.Contains(got[0].Message, "128Mi") || !strings.Contains(got[0].Message, "256Mi") {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY004ManifestDiffers(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	manifest := filepath.Join(ctx.Dir, "deploy/operator/example-v2.connector.yaml")
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	withResources := strings.Replace(string(b), "\n  service:", "\n  resources:\n    limits: {memory: 1Gi}\n  service:", 1)
	if err := os.WriteFile(manifest, []byte(withResources), 0o644); err != nil {
		t.Fatal(err)
	}
	got := check(t, "DEPLOY-004", ctx)
	if len(got) != 1 || got[0].Path != "/spec/sizing/containers/0/limits/memory" ||
		!strings.Contains(got[0].Message, "1Gi") || !strings.Contains(got[0].Message, "256Mi") {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY004UnsetIsAccepted(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	ctx.Rendered, _ = os.ReadFile("../../testdata/rendered/no-resources.yaml")
	if got := check(t, "DEPLOY-004", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY004EquivalentQuantities(t *testing.T) {
	sizing := `      - name: connector
        requests: { cpu: "0.1", memory: 0.125Gi }
        limits: { memory: 0.25Gi }`
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizing)
	ctx.Rendered = renderedExampleV2(t)
	if got := check(t, "DEPLOY-004", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	ctx.Rendered = []byte(strings.ReplaceAll(string(ctx.Rendered), "128Mi", "1024Mi"))
	sizing = strings.ReplaceAll(sizing, "0.125Gi", "1Gi")
	ctx2 := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizing)
	ctx2.Rendered = ctx.Rendered
	if got := check(t, "DEPLOY-004", ctx2); len(got) != 0 {
		t.Errorf("1024Mi vs 1Gi: %v", got)
	}
}

func TestDEPLOY004ContainerNotInSizingIsIgnored(t *testing.T) {
	sizing := `      - name: unrelated
        requests: { memory: 1Ti }`
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizing)
	ctx.Rendered = renderedExampleV2(t)
	if got := check(t, "DEPLOY-004", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDeployRulesSkippedForExternalOnly(t *testing.T) {
	d, err := descriptor.Parse([]byte(`apiVersion: catalog.otilm.com/v1
kind: Connector
metadata: { id: ext }
spec:
  deployment:
    external: { description: runs outside Kubernetes }
`))
	if err != nil {
		t.Fatal(err)
	}
	ctx := &Context{Dir: t.TempDir(), Descriptor: d, Rendered: []byte("kind: [")}
	for _, id := range []string{"DEPLOY-001", "DEPLOY-002", "DEPLOY-003", "DEPLOY-004"} {
		if got := check(t, id, ctx); len(got) != 0 {
			t.Errorf("%s: %v", id, got)
		}
	}
	ctx.Descriptor = nil
	for _, id := range []string{"DEPLOY-001", "DEPLOY-002", "DEPLOY-003", "DEPLOY-004"} {
		if got := check(t, id, ctx); len(got) != 0 {
			t.Errorf("%s without a descriptor: %v", id, got)
		}
	}
}

func TestDeployRulesSkipUndeclaredChartAndManifest(t *testing.T) {
	ctx := repoContext(t, "../../testdata/repos/minimal")
	for _, id := range []string{"DEPLOY-001", "DEPLOY-002", "DEPLOY-003", "DEPLOY-004"} {
		if got := check(t, id, ctx); len(got) != 0 {
			t.Errorf("%s: %v", id, got)
		}
	}
}

func TestDEPLOY003WorkloadWithoutContainers(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	ctx.Rendered = []byte("kind: Deployment\nspec:\n  template:\n    spec: {}\n")
	got := check(t, "DEPLOY-003", ctx)
	if len(got) != 1 || !strings.Contains(got[0].Message, "no containers") {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY004UnparsableSizingQuantityIsLeftToDESC006(t *testing.T) {
	sizing := `      - name: connector
        requests: { memory: lots }`
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizing)
	ctx.Rendered = renderedExampleV2(t)
	if got := check(t, "DEPLOY-004", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY004ComparesNativeSidecar(t *testing.T) {
	sizing := sizingMatching + `
      - name: broker
        requests: { cpu: 100m }`
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizing)
	rendered, err := os.ReadFile("../../testdata/rendered/native-sidecar.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ctx.Rendered = rendered
	if got := check(t, "DEPLOY-003", ctx); len(got) != 0 {
		t.Errorf("DEPLOY-003: %v", got)
	}
	got := check(t, "DEPLOY-004", ctx)
	if len(got) != 1 || got[0].Path != "/spec/sizing/containers/1/requests/cpu" || !strings.Contains(got[0].Message, "broker") {
		t.Fatalf("got %v", got)
	}
}

func TestChartConnectorContainerIgnoresInitContainers(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	containers := []deploy.Container{
		{Name: "app"},
		{Name: "example-v2-connector", Init: true},
	}
	if got, ok := chartConnectorContainer(containers, ctx.Descriptor); !ok || got.Name != "app" {
		t.Errorf("picked %+v", got)
	}
	if got, ok := chartConnectorContainer([]deploy.Container{{Name: "only", Init: true}}, ctx.Descriptor); ok {
		t.Errorf("picked an init container: %+v", got)
	}
}

func TestDEPLOY003FindsConnectorInALaterWorkload(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	ctx.Rendered = []byte(`kind: Deployment
spec:
  template:
    spec:
      containers:
        - name: cache
          image: redis:7
          ports: [{ containerPort: 6379 }]
---
kind: StatefulSet
spec:
  template:
    spec:
      containers:
        - name: example-v2-connector
          image: ` + exampleV2Image + `:1.0.0
          ports: [{ containerPort: 8080 }]
`)
	if got := check(t, "DEPLOY-003", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY001ChartYAMLSymlinkOutsideTheRepository(t *testing.T) {
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizingMatching)
	chartYAML := filepath.Join(ctx.Dir, "deploy/charts/example-v2/Chart.yaml")
	outside := filepath.Join(t.TempDir(), "Chart.yaml")
	if err := os.Rename(chartYAML, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, chartYAML); err != nil {
		t.Fatal(err)
	}
	got := check(t, "DEPLOY-001", ctx)
	if len(got) != 1 || got[0].Path != "/spec/deployment/kubernetes/chart/path" || !strings.Contains(got[0].Message, "inside the repository") {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY004MatchesSidecarsInTheConnectorPodOnly(t *testing.T) {
	sizing := sizingMatching + `
      - name: metrics
        requests: { cpu: 100m }`
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizing)
	ctx.Rendered = []byte(`kind: Deployment
spec:
  template:
    spec:
      containers:
        - name: cache
          image: redis:7
        - name: metrics
          image: example.com/metrics:1
          resources: { requests: { cpu: 50m } }
---
kind: StatefulSet
spec:
  template:
    spec:
      containers:
        - name: example-v2-connector
          image: ` + exampleV2Image + `:1.0.0
          ports: [{ containerPort: 8080 }]
          resources: { requests: { cpu: 100m, memory: 128Mi }, limits: { memory: 256Mi } }
        - name: metrics
          image: example.com/metrics:1
          resources: { requests: { cpu: 100m } }
`)
	if got := check(t, "DEPLOY-004", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDEPLOY004EscapesResourceNamesInThePointer(t *testing.T) {
	sizing := `      - name: connector
        limits: { nvidia.com/gpu: "1" }`
	ctx := deployContext(t, "example-v2-connector", exampleV2Image, 8080, sizing)
	ctx.Rendered = []byte(`kind: Deployment
spec:
  template:
    spec:
      containers:
        - name: example-v2-connector
          image: ` + exampleV2Image + `:1.0.0
          resources:
            limits: { nvidia.com/gpu: "2" }
`)
	got := check(t, "DEPLOY-004", ctx)
	if len(got) != 1 || got[0].Path != "/spec/sizing/containers/0/limits/nvidia.com~1gpu" {
		t.Errorf("got %v", got)
	}
}
