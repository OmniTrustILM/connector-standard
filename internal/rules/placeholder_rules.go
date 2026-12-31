package rules

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

const ruleLayout003 = "LAYOUT-003"

var (
	// descriptorPlaceholder matches a value that is one <...>.
	descriptorPlaceholder = regexp.MustCompile(`^<[^<>]+>$`)
	// pagePlaceholder matches a line that is one <...> with several words, the
	// first with a capital letter. An HTML tag with attributes has a "=".
	pagePlaceholder = regexp.MustCompile(`^<[A-Z][^<>=]* [^<>=]*>$`)
	// exampleHost matches the hosts that RFC 2606 reserves for examples.
	exampleHost = regexp.MustCompile(`(?i)^(.+\.)?(example|example\.(com|net|org))(:\d+)?$`)
)

// checkPlaceholders reports what connector-check init leaves for the author to
// fill in: placeholders in the descriptor, the README and the documentation
// pages, and the example registry. The operator manifest is not read, because
// its placeholders are for the person who deploys the connector.
func checkPlaceholders(ctx *Context) []Finding {
	findings := pagePlaceholders(ctx.Dir, "README.md")
	if ctx.Descriptor == nil {
		return findings
	}
	var root yaml.Node
	if err := yaml.Unmarshal(ctx.Raw, &root); err == nil {
		findings = append(findings, descriptorPlaceholders(&root, nil)...)
	}
	if k := kubernetesDeployment(ctx); k != nil {
		if host, _, ok := strings.Cut(k.Image, "/"); ok && exampleHost.MatchString(host) {
			findings = append(findings, warningAt(ruleLayout003, kubernetesPath+"/image", "%s is an example registry: name the one that holds the image", host))
		}
	}
	return append(findings, docsPlaceholders(ctx)...)
}

func descriptorPlaceholders(n *yaml.Node, path []string) []Finding {
	var findings []Finding
	switch n.Kind {
	case yaml.ScalarNode:
		if descriptorPlaceholder.MatchString(n.Value) {
			findings = append(findings, warningAt(ruleLayout003, descriptor.Pointer(path...), "the value is a placeholder: replace it"))
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			findings = append(findings, descriptorPlaceholders(n.Content[i+1], append(path, n.Content[i].Value))...)
		}
	case yaml.SequenceNode:
		for i, item := range n.Content {
			findings = append(findings, descriptorPlaceholders(item, append(path, strconv.Itoa(i)))...)
		}
	case yaml.DocumentNode:
		for _, item := range n.Content {
			findings = append(findings, descriptorPlaceholders(item, path)...)
		}
	}
	return findings
}

// docsPlaceholders reads the Markdown pages below spec.docs.path. A path that
// cannot be read is reported by DOCS-001.
func docsPlaceholders(ctx *Context) []Finding {
	docs := ctx.Descriptor.Spec.Docs.Path
	dir, err := resolveInside(ctx.Dir, docs)
	if err != nil {
		return nil
	}
	var findings []Finding
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || filepath.Ext(path) != ".md" {
			return nil
		}
		if rel, err := filepath.Rel(dir, path); err == nil {
			findings = append(findings, pagePlaceholders(ctx.Dir, filepath.Join(docs, rel))...)
		}
		return nil
	})
	return findings
}

// pagePlaceholders returns at most one finding for the Markdown file rel, with
// the first placeholder outside a fenced code block.
func pagePlaceholders(dir, rel string) []Finding {
	raw, err := readInside(dir, rel)
	if err != nil {
		return nil
	}
	first, count, fence := 0, 0, ""
	for i, line := range strings.Split(string(raw), "\n") {
		marker := fenceMarker(line)
		switch {
		case fence != "":
			if strings.HasPrefix(marker, fence) && marker == strings.TrimSpace(line) {
				fence = ""
			}
		case marker != "":
			fence = marker
		case pagePlaceholder.MatchString(strings.TrimRight(line, " \t\r")):
			count++
			if first == 0 {
				first = i + 1
			}
		}
	}
	if count == 0 {
		return nil
	}
	return []Finding{warningAt(ruleLayout003, filepath.ToSlash(rel), "placeholders to replace: %d, the first in line %d", count, first)}
}

// fenceMarker returns the backticks or tildes that open or close a fenced code
// block on line, or "" when there are fewer than three.
func fenceMarker(line string) string {
	line = strings.TrimSpace(line)
	for _, c := range []string{"`", "~"} {
		if marker := line[:len(line)-len(strings.TrimLeft(line, c))]; len(marker) >= 3 {
			return marker
		}
	}
	return ""
}
