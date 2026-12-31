package rules

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"

	"go.yaml.in/yaml/v3"
)

const (
	ruleDeploy005 = "DEPLOY-005"
	chartLib      = "chart-lib"
)

var (
	templateComment = regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`)
	// chartLibDefinition matches the define or block action of a template with a
	// name of chart-lib.
	chartLibDefinition = regexp.MustCompile("\\{\\{-?\\s*(?:define|block)\\s+[\"`](" + chartLib + "\\.[^\"`]+)[\"`]")
)

// checkChartLibTemplates reports the templates of chart-lib that a chart with
// this dependency defines itself: Helm keeps one definition of a name, so the
// chart would replace the library's. A chart that cannot be read is reported by
// DEPLOY-001 and DEPLOY-003.
func checkChartLibTemplates(ctx *Context) []Finding {
	k := kubernetesDeployment(ctx)
	if k == nil || k.Chart.Path == "" {
		return nil
	}
	chartDir, err := resolveInside(ctx.Dir, k.Chart.Path)
	if err != nil || !dependsOnChartLib(ctx.Dir, k.Chart.Path) {
		return nil
	}
	var findings []Finding
	_ = filepath.WalkDir(filepath.Join(chartDir, "templates"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(chartDir, path)
		if err != nil {
			return nil
		}
		rel = filepath.Join(k.Chart.Path, rel)
		raw, err := readInside(ctx.Dir, rel)
		if err != nil {
			return nil
		}
		for _, m := range chartLibDefinition.FindAllSubmatch(templateComment.ReplaceAll(raw, nil), -1) {
			findings = append(findings, warningAt(ruleDeploy005, filepath.ToSlash(rel),
				"defines the template %q, which replaces the one of %s", m[1], chartLib))
		}
		return nil
	})
	return findings
}

func dependsOnChartLib(dir, chartPath string) bool {
	raw, err := readInside(dir, filepath.Join(chartPath, "Chart.yaml"))
	if err != nil {
		return false
	}
	type dependency struct {
		Name string `yaml:"name"`
	}
	var chart struct {
		Dependencies []dependency `yaml:"dependencies"`
	}
	if err := yaml.Unmarshal(raw, &chart); err != nil {
		return false
	}
	return slices.ContainsFunc(chart.Dependencies, func(d dependency) bool { return d.Name == chartLib })
}
