package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrHelmNotFound means the helm executable is not on PATH.
var ErrHelmNotFound = errors.New("helm is not installed or not on PATH")

// maxReleaseName is Helm's limit on release names, and shortReleaseName the
// release name used for a chart whose name is longer.
const (
	maxReleaseName   = 53
	shortReleaseName = "connector"
)

// SkippedDirs are not part of the connector repository's own tree.
var SkippedDirs = map[string]bool{".git": true, "node_modules": true, "vendor": true}

type dependency struct {
	Name       string `yaml:"name"`
	Repository string `yaml:"repository"`
}

type chartFile struct {
	Name         string       `yaml:"name"`
	Dependencies []dependency `yaml:"dependencies"`
}

// RenderChart renders the chart at chartPath, relative to repoDir, with its
// default values, using the chart name as the release name when Helm allows it.
// It works on a staged copy of the repository, so the repository
// is never written to and local dependencies inside it resolve: when Chart.yaml
// declares dependencies they are built in the copy first. A symlink that
// resolves outside the repository, or a file:// dependency in Chart.yaml or
// Chart.lock outside it, is refused.
func RenderChart(ctx context.Context, repoDir, chartPath string) ([]byte, error) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		return nil, ErrHelmNotFound
	}
	root, err := RealPath(repoDir)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "connector-check-repo-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	stage, err := RealPath(tmp)
	if err != nil {
		return nil, err
	}

	chartDir := filepath.Join(stage, chartPath)
	if !inside(stage, chartDir) {
		return nil, fmt.Errorf("chart path %q is outside the repository", chartPath)
	}
	if err := stageRepository(root, stage); err != nil {
		return nil, fmt.Errorf("stage the repository: %w", err)
	}
	raw, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		return nil, fmt.Errorf("read Chart.yaml: %w", err)
	}
	var chart chartFile
	if err := yaml.Unmarshal(raw, &chart); err != nil {
		return nil, fmt.Errorf("read Chart.yaml: %w", err)
	}

	if err := checkLocalDependencies(stage, chartDir, "Chart.yaml", chart.Dependencies); err != nil {
		return nil, err
	}
	if err := checkChartLock(stage, chartDir); err != nil {
		return nil, err
	}
	if len(chart.Dependencies) > 0 {
		if _, err := runHelm(ctx, helm, "dependency", "build", chartDir); err != nil {
			return nil, err
		}
	}
	release := chart.Name
	if len(release) > maxReleaseName {
		release = shortReleaseName
	}
	return runHelm(ctx, helm, "template", "--", release, chartDir)
}

// checkChartLock applies checkLocalDependencies to Chart.lock, which Helm
// builds from when it is present.
func checkChartLock(stage, chartDir string) error {
	raw, err := os.ReadFile(filepath.Join(chartDir, "Chart.lock"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read Chart.lock: %w", err)
	}
	var lock struct {
		Dependencies []dependency `yaml:"dependencies"`
	}
	if err := yaml.Unmarshal(raw, &lock); err != nil {
		return fmt.Errorf("read Chart.lock: %w", err)
	}
	return checkLocalDependencies(stage, chartDir, "Chart.lock", lock.Dependencies)
}

// checkLocalDependencies refuses a file:// dependency, listed in file, that is
// absolute or resolves outside the staged repository.
func checkLocalDependencies(stage, chartDir, file string, deps []dependency) error {
	for _, dep := range deps {
		local, ok := strings.CutPrefix(dep.Repository, "file://")
		if ok && (filepath.IsAbs(local) || !inside(stage, filepath.Join(chartDir, local))) {
			return fmt.Errorf("dependency %s in %s: %s is outside the repository", dep.Name, file, dep.Repository)
		}
	}
	return nil
}

// RealPath returns dir as an absolute path with every symlink resolved, so
// that resolved paths below it compare against it.
func RealPath(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// stageRepository copies the tree under root into stage, without SkippedDirs
// and without stage itself, which is inside root when TMPDIR is.
// A symlink is recreated pointing at the staged copy of its target; one that
// resolves outside root is refused, and a dangling one is left out.
func stageRepository(root, stage string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(stage, rel)
		switch {
		case d.IsDir():
			if SkippedDirs[d.Name()] || path == stage {
				return filepath.SkipDir
			}
			return os.Mkdir(target, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			return stageSymlink(root, stage, path, target)
		case d.Type().IsRegular():
			return copyFile(path, target)
		}
		return nil
	})
}

func stageSymlink(root, stage, path, target string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !inside(root, resolved) {
		rel, _ := filepath.Rel(root, path)
		return fmt.Errorf("symlink %s resolves outside the repository", filepath.ToSlash(rel))
	}
	resolvedRel, _ := filepath.Rel(root, resolved)
	link, err := filepath.Rel(filepath.Dir(target), filepath.Join(stage, resolvedRel))
	if err != nil {
		return err
	}
	return os.Symlink(link, target)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// inside reports whether path is dir or below it, comparing cleaned paths.
func inside(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func runHelm(ctx context.Context, helm string, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, helm, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("helm %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
