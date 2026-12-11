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
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/OmniTrustILM/connector-standard/internal/redact"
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
// declares dependencies they are built in the copy first, with the HTTP(S)
// repositories they name registered in a Helm configuration of their own. A
// file:// dependency in Chart.yaml or Chart.lock outside the repository, or a
// symlink in the chart or a local dependency that resolves outside it, is
// refused; such a symlink elsewhere in the repository is left out of the copy.
func RenderChart(ctx context.Context, repoDir, chartPath string) ([]byte, error) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHelmNotFound, err)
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
	outsideLinks, err := stageRepository(root, stage)
	if err != nil {
		return nil, fmt.Errorf("stage the repository: %w", err)
	}
	if err := refuseOutsideLinks(stage, chartDir, outsideLinks); err != nil {
		return nil, err
	}
	if err := refuseLegacyRequirements(chartDir); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		return nil, fmt.Errorf("read Chart.yaml: %w", err)
	}
	var chart chartFile
	if err := yaml.Unmarshal(raw, &chart); err != nil {
		return nil, fmt.Errorf("read Chart.yaml: %w", err)
	}
	lock, err := readChartLock(chartDir)
	if err != nil {
		return nil, err
	}
	for _, deps := range []struct {
		file string
		list []dependency
	}{{"Chart.yaml", chart.Dependencies}, {"Chart.lock", lock}} {
		if err := checkLocalDependencies(stage, chartDir, deps.file, deps.list, outsideLinks); err != nil {
			return nil, err
		}
	}
	if len(chart.Dependencies) > 0 {
		if err := buildDependencies(ctx, helm, chartDir, slices.Concat(chart.Dependencies, lock)); err != nil {
			return nil, err
		}
	}
	release := chart.Name
	if len(release) > maxReleaseName {
		release = shortReleaseName
	}
	return runHelm(ctx, helm, nil, "template", "--", release, chartDir)
}

// refuseLegacyRequirements refuses a chart with requirements.yaml or
// requirements.lock, which Helm still reads for dependencies but the checks on
// Chart.yaml and Chart.lock do not cover.
func refuseLegacyRequirements(chartDir string) error {
	for _, file := range []string{"requirements.yaml", "requirements.lock"} {
		_, err := os.Lstat(filepath.Join(chartDir, file))
		if err == nil {
			return fmt.Errorf("the chart has %s: declare its dependencies in Chart.yaml and Chart.lock instead", file)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// buildDependencies runs helm dependency build with a Helm repository
// configuration that holds only the HTTP(S) repositories deps name, so the
// result does not depend on the repositories the caller has registered.
func buildDependencies(ctx context.Context, helm, chartDir string, deps []dependency) error {
	home, err := os.MkdirTemp("", "connector-check-helm-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	env := []string{
		"HELM_REPOSITORY_CONFIG=" + filepath.Join(home, "repositories.yaml"),
		"HELM_REPOSITORY_CACHE=" + filepath.Join(home, "cache"),
	}
	var urls []string
	for _, dep := range deps {
		isHTTP := strings.HasPrefix(dep.Repository, "https://") || strings.HasPrefix(dep.Repository, "http://")
		if isHTTP && !slices.Contains(urls, dep.Repository) {
			urls = append(urls, dep.Repository)
		}
	}
	for i, url := range urls {
		if _, err := runHelm(ctx, helm, env, "repo", "add", fmt.Sprintf("dependency-%d", i), url); err != nil {
			return err
		}
	}
	_, err = runHelm(ctx, helm, env, "dependency", "build", chartDir)
	return err
}

// readChartLock returns the dependencies of Chart.lock, which Helm builds
// from when it is present, and none when it is absent.
func readChartLock(chartDir string) ([]dependency, error) {
	raw, err := os.ReadFile(filepath.Join(chartDir, "Chart.lock"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Chart.lock: %w", err)
	}
	var lock struct {
		Dependencies []dependency `yaml:"dependencies"`
	}
	if err := yaml.Unmarshal(raw, &lock); err != nil {
		return nil, fmt.Errorf("read Chart.lock: %w", err)
	}
	return lock.Dependencies, nil
}

// checkLocalDependencies refuses a file:// dependency, listed in file, that is
// absolute, resolves outside the staged repository, or holds a symlink that
// resolves outside it.
func checkLocalDependencies(stage, chartDir, file string, deps []dependency, outsideLinks []string) error {
	for _, dep := range deps {
		local, ok := strings.CutPrefix(dep.Repository, "file://")
		if !ok {
			continue
		}
		dir := filepath.Join(chartDir, local)
		if filepath.IsAbs(local) || !inside(stage, dir) {
			return fmt.Errorf("dependency %s in %s: %s is outside the repository", dep.Name, file, dep.Repository)
		}
		if err := refuseOutsideLinks(stage, dir, outsideLinks); err != nil {
			return err
		}
	}
	return nil
}

// refuseOutsideLinks reports the first of outsideLinks, paths relative to
// stage, that lies in dir or in a directory reachable from it through
// directory symlinks, as helm would read it there.
func refuseOutsideLinks(stage, dir string, outsideLinks []string) error {
	if len(outsideLinks) == 0 {
		return nil
	}
	dirs, err := reachableDirs(dir)
	if err != nil {
		return err
	}
	for _, rel := range outsideLinks {
		for _, d := range dirs {
			if inside(d, filepath.Join(stage, rel)) {
				return fmt.Errorf("symlink %s resolves outside the repository", filepath.ToSlash(rel))
			}
		}
	}
	return nil
}

// reachableDirs returns the resolved path of dir and of every directory a
// symlink below it leads to, recursively; a missing dir yields none.
func reachableDirs(dir string) ([]string, error) {
	var dirs []string
	seen := map[string]bool{}
	var visit func(string) error
	visit = func(d string) error {
		resolved, err := filepath.EvalSymlinks(d)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || seen[resolved] {
			return err
		}
		seen[resolved] = true
		dirs = append(dirs, resolved)
		return filepath.WalkDir(resolved, func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.Type()&fs.ModeSymlink == 0 {
				return err
			}
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				return visit(path)
			}
			return nil
		})
	}
	return dirs, visit(dir)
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
// A symlink is recreated pointing at the staged copy of its target; a dangling
// one is left out, and so is one that resolves outside root, whose path
// relative to root is returned.
func stageRepository(root, stage string) ([]string, error) {
	var outside []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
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
			isOutside, err := stageSymlink(root, stage, path, target)
			if isOutside {
				outside = append(outside, rel)
			}
			return err
		case d.Type().IsRegular():
			return copyFile(path, target)
		}
		return nil
	})
	return outside, err
}

// stageSymlink recreates the symlink at path in the stage, and reports true,
// creating nothing, when it resolves outside root.
func stageSymlink(root, stage, path, target string) (bool, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !inside(root, resolved) {
		return true, nil
	}
	resolvedRel, _ := filepath.Rel(root, resolved)
	link, err := filepath.Rel(filepath.Dir(target), filepath.Join(stage, resolvedRel))
	if err != nil {
		return false, err
	}
	return false, os.Symlink(link, target)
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

// runHelm runs helm with env added to the environment. Its stderr, which
// becomes part of the error, is stripped of URL credentials and query values.
func runHelm(ctx context.Context, helm string, env []string, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, helm, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("helm %s: %w: %s", args[0], err, redact.Text(strings.TrimSpace(stderr.String())))
	}
	return stdout.Bytes(), nil
}
