package rules

import (
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"text/template/parse"

	"go.yaml.in/yaml/v3"
)

const (
	ruleDeploy005 = "DEPLOY-005"
	chartLib      = "chart-lib"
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
		for _, name := range chartLibDefinitions(string(raw)) {
			findings = append(findings, warningAt(ruleDeploy005, filepath.ToSlash(rel),
				"defines the template %q, which replaces the one of %s", name, chartLib))
		}
		return nil
	})
	return findings
}

// chartLibDefinitions returns the sorted names of the chart-lib templates that
// text defines, and none when text is not a valid template.
func chartLibDefinitions(text string) []string {
	trees := map[string]*parse.Tree{}
	tree := parse.New("")
	tree.Mode = parse.SkipFuncCheck
	if _, err := tree.Parse(text, "", "", trees); err != nil {
		return nil
	}
	return slices.DeleteFunc(slices.Sorted(maps.Keys(trees)), func(name string) bool {
		return !strings.HasPrefix(name, chartLib+".")
	})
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
