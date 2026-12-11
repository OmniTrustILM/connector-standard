//go:build integration

package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRenderChartMinimal(t *testing.T) {
	chart := "../../testdata/charts/minimal"
	before, err := os.ReadDir(chart)
	if err != nil {
		t.Fatal(err)
	}
	out, err := RenderChart(context.Background(), chart, ".")
	if errors.Is(err, ErrHelmNotFound) {
		t.Skip("helm is not installed")
	}
	if err != nil {
		t.Fatal(err)
	}
	containers, err := FromRendered(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(containers) != 1 || containers[0].ImageRepository != "example.com/ilm/minimal" || len(containers[0].Ports) != 1 || containers[0].Ports[0] != 8080 {
		t.Errorf("rendered: %+v", containers)
	}
	after, _ := os.ReadDir(chart)
	if len(after) != len(before) {
		t.Errorf("the chart directory was written to: %v", after)
	}
	if _, err := os.Stat(filepath.Join(chart, "charts")); err == nil {
		t.Error("dependency build wrote into the chart directory")
	}
}

func TestRenderChartMissingDirectory(t *testing.T) {
	if _, err := RenderChart(context.Background(), t.TempDir(), "."); err == nil {
		t.Error("want an error for a directory without Chart.yaml")
	}
}

func TestRenderChartHelmNotFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := RenderChart(context.Background(), "../../testdata/charts/minimal", "."); !errors.Is(err, ErrHelmNotFound) {
		t.Errorf("want ErrHelmNotFound, got %v", err)
	}
}

func TestRenderChartWithSiblingLibrary(t *testing.T) {
	repo := "../../testdata/repos/local-dependency"
	out, err := RenderChart(context.Background(), repo, "deploy/charts/app")
	if errors.Is(err, ErrHelmNotFound) {
		t.Skip("helm is not installed")
	}
	if err != nil {
		t.Fatal(err)
	}
	containers, err := FromRendered(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(containers) != 1 || containers[0].Name != "app" || containers[0].ImageRepository != "example.com/ilm/app" {
		t.Errorf("rendered: %+v", containers)
	}
	for _, p := range []string{"deploy/charts/app/charts", "deploy/charts/app/Chart.lock"} {
		if _, err := os.Stat(filepath.Join(repo, p)); err == nil {
			t.Errorf("dependency build wrote %s into the repository", p)
		}
	}
}
