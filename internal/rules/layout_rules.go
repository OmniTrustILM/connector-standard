package rules

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/OmniTrustILM/connector-standard/internal/deploy"
	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

var requiredDocPages = []string{"overview", "deployment", "integration-guide"}

const (
	ruleLayout001 = "LAYOUT-001"
	ruleLayout002 = "LAYOUT-002"
	ruleDocs001   = "DOCS-001"
)

func layoutRules() []Rule {
	return []Rule{
		{ID: ruleLayout001, Since: "1.0.0", Summary: "exactly one connector.yaml, at the repository root", Check: checkSingleDescriptor},
		{ID: ruleLayout002, Since: "1.0.0", Summary: "README.md exists; Dockerfile exists for a Kubernetes deployment", Check: checkRequiredFiles},
		{ID: ruleLayout003, Since: "1.1.0", Summary: "nothing that init leaves to fill in is left", Check: checkPlaceholders},
		{ID: ruleDocs001, Since: "1.0.0", Summary: "the required documentation pages exist", Check: checkDocsPages},
	}
}

func checkSingleDescriptor(ctx *Context) []Finding {
	if ctx.Dir == "" {
		return nil
	}
	found, err := FindDescriptors(ctx.Dir)
	if err != nil {
		return []Finding{errorAt(ruleLayout001, "", "cannot read the repository: %v", err)}
	}

	var findings []Finding
	hasRoot := false
	for _, rel := range found {
		if rel == descriptor.FileName {
			hasRoot = true
			continue
		}
		findings = append(findings, errorAt(ruleLayout001, rel, "a repository holds one connector; only the root %s is allowed", descriptor.FileName))
	}
	if !hasRoot {
		findings = append(findings, errorAt(ruleLayout001, descriptor.FileName, "%s is missing at the repository root", descriptor.FileName))
	}
	return findings
}

// FindDescriptors returns the paths, relative to dir, of every descriptor in the
// repository, without searching deploy.SkippedDirs. A symlinked dir is followed;
// symlinks inside the tree are not.
func FindDescriptors(dir string) ([]string, error) {
	root, err := deploy.RealPath(dir)
	if err != nil {
		return nil, err
	}
	var found []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && deploy.SkippedDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == descriptor.FileName {
			rel, _ := filepath.Rel(root, p)
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	return found, err
}

func checkRequiredFiles(ctx *Context) []Finding {
	if ctx.Dir == "" {
		return nil
	}
	var findings []Finding
	if !isFile(filepath.Join(ctx.Dir, "README.md")) {
		findings = append(findings, errorAt(ruleLayout002, "README.md", "README.md is missing"))
	}
	if ctx.Descriptor != nil && ctx.Descriptor.Spec.Deployment.Kubernetes != nil && !isFile(filepath.Join(ctx.Dir, "Dockerfile")) {
		findings = append(findings, errorAt(ruleLayout002, "Dockerfile", "Dockerfile is missing; a Kubernetes deployment needs one"))
	}
	return findings
}

func checkDocsPages(ctx *Context) []Finding {
	if ctx.Descriptor == nil {
		return nil
	}
	const path = "/spec/docs/path"
	docs := ctx.Descriptor.Spec.Docs.Path
	if _, err := resolveInside(ctx.Dir, docs); err != nil {
		return []Finding{errorAt(ruleDocs001, path, "docs path: %v", err)}
	}
	var findings []Finding
	for _, page := range requiredDocPages {
		if isFileInside(ctx.Dir, filepath.Join(docs, page+".md")) || isFileInside(ctx.Dir, filepath.Join(docs, page, "index.md")) {
			continue
		}
		findings = append(findings, errorAt(ruleDocs001, path, "page %q is missing: add %s.md or %s/index.md under %s",
			page, page, page, ctx.Descriptor.Spec.Docs.Path))
	}
	return findings
}

// resolveInside returns the resolved path of rel below dir. It fails when rel is
// absolute, climbs out of dir, does not exist, or leaves dir through a symlink.
func resolveInside(dir, rel string) (string, error) {
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%q must be a relative path inside the repository", rel)
	}
	root, err := deploy.RealPath(dir)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, clean))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%q does not exist", rel)
	}
	if err != nil {
		return "", err
	}
	if inside, err := filepath.Rel(root, resolved); err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%q must resolve to a path inside the repository", rel)
	}
	return resolved, nil
}

// readInside reads the regular file that rel resolves to inside dir.
func readInside(dir, rel string) ([]byte, error) {
	resolved, err := resolveInside(dir, rel)
	if err != nil {
		return nil, err
	}
	if !isFile(resolved) {
		return nil, fmt.Errorf("%q is not a regular file", rel)
	}
	return os.ReadFile(resolved)
}

// isFileInside reports whether rel resolves to a regular file inside dir.
func isFileInside(dir, rel string) bool {
	resolved, err := resolveInside(dir, rel)
	return err == nil && isFile(resolved)
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// ResolveInside is resolveInside for callers outside the package.
func ResolveInside(dir, rel string) (string, error) {
	return resolveInside(dir, rel)
}
