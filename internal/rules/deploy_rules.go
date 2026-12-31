package rules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/OmniTrustILM/connector-standard/internal/deploy"
	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

const (
	kubernetesPath       = "/spec/deployment/kubernetes"
	operatorManifestPath = kubernetesPath + "/operator/manifest"
)

const (
	ruleDeploy001 = "DEPLOY-001"
	ruleDeploy002 = "DEPLOY-002"
	ruleDeploy003 = "DEPLOY-003"
	ruleDeploy004 = "DEPLOY-004"
)

func deployRules() []Rule {
	return []Rule{
		{ID: ruleDeploy001, Since: "1.0.0", Summary: "the chart path holds a Chart.yaml named like chart.name", Check: checkChartName},
		{ID: ruleDeploy002, Since: "1.0.0", Summary: "the operator manifest matches the declared image and port", Check: checkOperatorManifest},
		{ID: ruleDeploy003, Since: "1.0.0", Summary: "the rendered chart matches the declared image and port", Check: checkRenderedChart},
		{ID: ruleDeploy004, Since: "1.0.0", Summary: "requests and limits a chart or manifest sets equal sizing.containers where sizing declares them", Check: checkDeployResources},
		{ID: ruleDeploy005, Since: "1.1.0", Summary: "a chart that uses chart-lib replaces none of its templates", Check: checkChartLibTemplates},
	}
}

// kubernetesDeployment is the declared Kubernetes deployment, or nil when there
// is none to check.
func kubernetesDeployment(ctx *Context) *descriptor.Kubernetes {
	if ctx.Descriptor == nil {
		return nil
	}
	return ctx.Descriptor.Spec.Deployment.Kubernetes
}

func checkChartName(ctx *Context) []Finding {
	k := kubernetesDeployment(ctx)
	if k == nil || k.Chart.Path == "" {
		return nil
	}
	const pathPtr = kubernetesPath + "/chart/path"
	if _, err := resolveInside(ctx.Dir, k.Chart.Path); err != nil {
		return []Finding{errorAt(ruleDeploy001, pathPtr, "chart path: %v", err)}
	}
	chartYAML, err := resolveInside(ctx.Dir, filepath.Join(k.Chart.Path, "Chart.yaml"))
	if err != nil {
		return []Finding{errorAt(ruleDeploy001, pathPtr, "%s has no readable Chart.yaml: %v", k.Chart.Path, err)}
	}
	raw, err := os.ReadFile(chartYAML)
	if err != nil {
		return []Finding{errorAt(ruleDeploy001, pathPtr, "%s has no readable Chart.yaml: %v", k.Chart.Path, err)}
	}
	var chart struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal(raw, &chart); err != nil {
		return []Finding{errorAt(ruleDeploy001, pathPtr, "Chart.yaml in %s: %v", k.Chart.Path, err)}
	}
	if chart.Name != k.Chart.Name {
		return []Finding{errorAt(ruleDeploy001, kubernetesPath+"/chart/name", "Chart.yaml names the chart %q, the descriptor says %q", chart.Name, k.Chart.Name)}
	}
	return nil
}

func checkOperatorManifest(ctx *Context) []Finding {
	k := kubernetesDeployment(ctx)
	if k == nil || k.Operator.Manifest == "" {
		return nil
	}
	raw, err := readOperatorManifest(ctx, k)
	if err != nil {
		return []Finding{errorAt(ruleDeploy002, operatorManifestPath, "%v", err)}
	}
	return OperatorManifestFindings(raw, k)
}

// OperatorManifestFindings applies DEPLOY-002 to the operator manifest raw of
// the Kubernetes deployment k.
func OperatorManifestFindings(raw []byte, k *descriptor.Kubernetes) []Finding {
	containers, err := deploy.FromConnectorManifest(raw)
	if err != nil {
		return []Finding{errorAt(ruleDeploy002, operatorManifestPath, "%v", err)}
	}
	return compareImageAndPort(ruleDeploy002, operatorManifestPath, "the operator manifest", containers[0], k)
}

func checkRenderedChart(ctx *Context) []Finding {
	k := kubernetesDeployment(ctx)
	if k == nil || ctx.Rendered == nil {
		return nil
	}
	const pathPtr = kubernetesPath + "/chart/path"
	containers, err := deploy.FromRendered(ctx.Rendered)
	if err != nil {
		return []Finding{errorAt(ruleDeploy003, pathPtr, "%v", err)}
	}
	connector, ok := chartConnectorContainer(containers, ctx.Descriptor)
	if !ok {
		return []Finding{errorAt(ruleDeploy003, pathPtr, "the rendered workload has no containers")}
	}
	return compareImageAndPort(ruleDeploy003, pathPtr, "the rendered chart", connector, k)
}

func compareImageAndPort(rule, path, what string, c deploy.Container, k *descriptor.Kubernetes) []Finding {
	var findings []Finding
	if c.ImageRepository != k.Image {
		findings = append(findings, errorAt(rule, path, "%s uses image %q, the descriptor says %q", what, c.ImageRepository, k.Image))
	}
	if !slices.Contains(c.Ports, int32(k.Port)) {
		findings = append(findings, errorAt(rule, path, "%s does not expose port %d (it exposes %v)", what, k.Port, c.Ports))
	}
	return findings
}

// chartConnectorContainer picks the connector's container of a rendered chart
// among the main containers of all its workloads: the one named like the
// connector id, else like the chart, else the first. It reports false when there
// is no main container.
func chartConnectorContainer(containers []deploy.Container, d *descriptor.Descriptor) (deploy.Container, bool) {
	main := slices.DeleteFunc(slices.Clone(containers), func(c deploy.Container) bool { return c.Init })
	if len(main) == 0 {
		return deploy.Container{}, false
	}
	for _, name := range []string{d.Metadata.ID, d.Spec.Deployment.Kubernetes.Chart.Name} {
		for _, c := range main {
			if c.Name == name {
				return c, true
			}
		}
	}
	return main[0], true
}

func operatorContainers(ctx *Context, k *descriptor.Kubernetes) ([]deploy.Container, error) {
	raw, err := readOperatorManifest(ctx, k)
	if err != nil {
		return nil, err
	}
	return deploy.FromConnectorManifest(raw)
}

func readOperatorManifest(ctx *Context, k *descriptor.Kubernetes) ([]byte, error) {
	path, err := resolveInside(ctx.Dir, k.Operator.Manifest)
	if err != nil {
		return nil, fmt.Errorf("operator manifest: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("operator manifest: %w", err)
	}
	return raw, nil
}

// checkDeployResources compares requests and limits only where both the chart
// or manifest and the sizing declare the quantity; an unset quantity is accepted.
// Unreadable manifests and renders are reported by DEPLOY-002 and DEPLOY-003, and
// unparseable sizing quantities by DESC-006, so they are not reported here. The
// sizing container named "connector" or like the connector id stands for the
// connector container; other sizing containers match by name within the
// connector container's pod.
func checkDeployResources(ctx *Context) []Finding {
	k := kubernetesDeployment(ctx)
	if k == nil || ctx.Descriptor.Spec.Sizing == nil {
		return nil
	}
	var chart []deploy.Container
	var chartConnector deploy.Container
	if ctx.Rendered != nil {
		if c, err := deploy.FromRendered(ctx.Rendered); err == nil {
			chartConnector, _ = chartConnectorContainer(c, ctx.Descriptor)
			chart = connectorPod(c, chartConnector)
		}
	}
	var manifest []deploy.Container
	if k.Operator.Manifest != "" {
		manifest, _ = operatorContainers(ctx, k)
	}

	var findings []Finding
	for i, sized := range ctx.Descriptor.Spec.Sizing.Containers {
		isConnector := isConnectorSizing(sized.Name, ctx.Descriptor)
		if c, ok := matchChartContainer(chart, chartConnector, sized.Name, isConnector); ok {
			findings = append(findings, compareResources(i, sized, c, "the chart")...)
		}
		if isConnector && len(manifest) > 0 {
			findings = append(findings, compareResources(i, sized, manifest[0], "the operator manifest")...)
		}
	}
	return findings
}

// isConnectorSizing reports whether the sizing container name stands for the
// connector container: "connector" or the connector id.
func isConnectorSizing(name string, d *descriptor.Descriptor) bool {
	return name == deploy.ConnectorContainerName || name == d.Metadata.ID
}

// connectorPod returns the containers of the connector container's workload, or
// none when no connector container was picked.
func connectorPod(containers []deploy.Container, connector deploy.Container) []deploy.Container {
	if connector.Name == "" {
		return nil
	}
	return slices.DeleteFunc(containers, func(c deploy.Container) bool { return c.Workload != connector.Workload })
}

func matchChartContainer(chart []deploy.Container, connector deploy.Container, name string, isConnector bool) (deploy.Container, bool) {
	if isConnector && connector.Name != "" {
		return connector, true
	}
	for _, c := range chart {
		if c.Name == name {
			return c, true
		}
	}
	return deploy.Container{}, false
}

func compareResources(index int, sized descriptor.Container, c deploy.Container, what string) []Finding {
	var findings []Finding
	for _, kind := range []struct {
		name         string
		sized, found map[string]string
	}{
		{"requests", sized.Requests, c.Requests},
		{"limits", sized.Limits, c.Limits},
	} {
		for _, res := range sortedKeys(kind.found) {
			want, declared := kind.sized[res]
			if !declared {
				continue
			}
			path := descriptor.Pointer("spec", "sizing", "containers", strconv.Itoa(index), kind.name, res)
			differ, err := quantitiesDiffer(kind.found[res], want)
			if errors.Is(err, errSizingQuantity) {
				continue
			}
			if err != nil {
				findings = append(findings, errorAt(ruleDeploy004, path, "%s sets %s.%s of container %q to %q: %v", what, kind.name, res, sized.Name, kind.found[res], err))
			} else if differ {
				findings = append(findings, errorAt(ruleDeploy004, path, "%s sets %s.%s of container %q to %s, sizing says %s", what, kind.name, res, sized.Name, kind.found[res], want))
			}
		}
	}
	return findings
}

var errSizingQuantity = errors.New("sizing quantity does not parse")

func quantitiesDiffer(a, b string) (bool, error) {
	qa, err := resource.ParseQuantity(a)
	if err != nil {
		return false, err
	}
	qb, err := resource.ParseQuantity(b)
	if err != nil {
		return false, errSizingQuantity
	}
	return qa.Cmp(qb) != 0, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
