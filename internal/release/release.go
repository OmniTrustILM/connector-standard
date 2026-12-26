// Package release builds the catalog release manifest of a connector repository.
package release

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/Masterminds/semver/v3"
	"github.com/google/go-containerregistry/pkg/name"
	"go.yaml.in/yaml/v3"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
	"github.com/OmniTrustILM/connector-standard/internal/registry"
	"github.com/OmniTrustILM/connector-standard/internal/rules"
	"github.com/OmniTrustILM/connector-standard/internal/schemacheck"
)

// Options describe one release. Dir holds the repository tree at Source.Commit.
type Options struct {
	Dir             string
	Publisher       string
	Version         string
	ImageTag        string // defaults to Version
	ChartVersion    string // defaults to the version in the chart's Chart.yaml
	ChartRepository string // oci://<registry>/<path> the chart is published under
	Source          catalog.Source
	Notes           string
	Installers      []Installer
	CreatedBy       string
}

// Installer is an installer of an external deployment as it was released.
type Installer struct {
	Name   string `yaml:"name"`
	URL    string `yaml:"url"`
	SHA256 string `yaml:"sha256"`
	Signed *bool  `yaml:"signed"`
}

// Version returns the release version: given when set, else the tag without a
// leading v when it is a semantic version.
func Version(given, tag string) (string, error) {
	if given != "" {
		return given, nil
	}
	if v := strings.TrimPrefix(tag, "v"); tag != "" {
		if _, err := semver.StrictNewVersion(v); err == nil {
			return v, nil
		}
		return "", fmt.Errorf("tag %q is not a semantic version; give --version", tag)
	}
	return "", errors.New("the ref is not a tag; give --version")
}

// Build reads the repository and resolves and verifies its artifacts.
func Build(ctx context.Context, opts Options, reg *registry.Client) (*catalog.ReleaseManifest, error) {
	raw, err := readFile(opts.Dir, descriptor.FileName)
	if err != nil {
		return nil, err
	}
	d, err := descriptor.Parse(raw)
	if err != nil {
		return nil, err
	}
	var verbatim map[string]any
	if err := yaml.Unmarshal(raw, &verbatim); err != nil {
		return nil, err
	}
	notes, changes, err := ParseNotes(opts.Notes)
	if err != nil {
		return nil, err
	}
	m := &catalog.ReleaseManifest{
		APIVersion:   "catalog.otilm.com/v1",
		Kind:         "ReleaseManifest",
		Publisher:    opts.Publisher,
		ID:           d.Metadata.ID,
		Version:      opts.Version,
		Source:       opts.Source,
		Descriptor:   verbatim,
		Docs:         catalog.Docs{Commit: opts.Source.Commit, Path: d.Spec.Docs.Path},
		ReleaseNotes: notes,
		Changes:      changes,
		CreatedBy:    opts.CreatedBy,
	}
	if m.Icon, err = icon(opts.Dir, d.Metadata.Icon); err != nil {
		return nil, err
	}
	if m.Artifacts.External, err = external(d.Spec.Deployment.External, opts.Installers); err != nil {
		return nil, err
	}
	if d.Spec.Deployment.Kubernetes != nil {
		if err := kubernetes(ctx, opts, reg, d, m); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// external returns the installers ext declares, each with the values of the
// released installer of its name when there is one.
func external(ext *descriptor.External, released []Installer) ([]catalog.ExternalArtifact, error) {
	var out []catalog.ExternalArtifact
	if ext != nil {
		for _, a := range ext.Artifacts {
			out = append(out, catalog.ExternalArtifact{Name: a.Name, URL: a.URL, SHA256: a.SHA256, Signed: a.Signed != nil && *a.Signed})
		}
	}
	for _, r := range released {
		i := slices.IndexFunc(out, func(a catalog.ExternalArtifact) bool { return a.Name == r.Name })
		if i < 0 {
			return nil, fmt.Errorf("%s declares no installer %q", descriptor.FileName, r.Name)
		}
		out[i] = catalog.ExternalArtifact{Name: r.Name, URL: r.URL, SHA256: r.SHA256, Signed: *r.Signed}
	}
	return out, nil
}

// ParseInstallers reads the list of released installers. Every entry holds all
// fields, and no name repeats.
func ParseInstallers(raw []byte) ([]Installer, error) {
	const file = "installers file"
	if err := schemacheck.CheckDocuments(raw, file); err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var installers []Installer
	if err := dec.Decode(&installers); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if installers == nil {
		return nil, fmt.Errorf("%s holds no list", file)
	}
	seen := map[string]bool{}
	for i, r := range installers {
		if r.Name == "" || r.URL == "" || r.SHA256 == "" || r.Signed == nil {
			return nil, fmt.Errorf("%s: entry %d needs name, url, sha256 and signed", file, i+1)
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("%s: more than one entry for %q", file, r.Name)
		}
		seen[r.Name] = true
	}
	return installers, nil
}

func kubernetes(ctx context.Context, opts Options, reg *registry.Client, d *descriptor.Descriptor, m *catalog.ReleaseManifest) error {
	k := d.Spec.Deployment.Kubernetes
	var err error
	if m.Artifacts.OperatorManifest, err = operatorManifest(opts.Dir, k.Operator.Manifest); err != nil {
		return err
	}
	tag := opts.ImageTag
	if tag == "" {
		tag = opts.Version
	}
	if k.Image != "" {
		img, keyID, err := image(ctx, reg, k.Image, tag)
		if err != nil {
			return err
		}
		if err := hasArchitectures(img, d.Spec.Compatibility.Architectures); err != nil {
			return err
		}
		m.Artifacts.Image = img
		m.Signatures.Image = &catalog.Signature{KeyID: keyID}
	}
	for _, c := range k.CompanionImages {
		img, keyID, err := companion(ctx, reg, c, tag)
		if err != nil {
			return err
		}
		if err := hasArchitectures(img, d.Spec.Compatibility.Architectures); err != nil {
			return err
		}
		m.Artifacts.CompanionImages = append(m.Artifacts.CompanionImages, catalog.CompanionImage{Name: c, Image: *img})
		m.Signatures.CompanionImages = append(m.Signatures.CompanionImages, catalog.CompanionSignature{Name: c, KeyID: keyID})
	}
	chart, keyID, err := resolveChart(ctx, opts, reg, k.Chart)
	if err != nil || chart == nil {
		return err
	}
	m.Artifacts.Chart = chart
	m.Signatures.Chart = &catalog.Signature{KeyID: keyID}
	return nil
}

// hasArchitectures requires a linux manifest in img for every architecture in archs.
func hasArchitectures(img *catalog.Image, archs []string) error {
	for _, arch := range archs {
		if !slices.ContainsFunc(img.Platforms, func(p catalog.Platform) bool { return p.OS == "linux" && p.Arch == arch }) {
			return fmt.Errorf("image %s:%s has no linux/%s manifest", img.Ref, img.Tag, arch)
		}
	}
	return nil
}

// image resolves the repository of ref at tag; a tag or digest in ref is ignored.
func image(ctx context.Context, reg *registry.Client, ref, tag string) (*catalog.Image, string, error) {
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return nil, "", fmt.Errorf("image %q: %w", ref, err)
	}
	repo := parsed.Context().Name()
	resolved, err := reg.Image(ctx, repo+":"+tag)
	if err != nil {
		return nil, "", err
	}
	return &catalog.Image{Ref: repo, Tag: tag, Digest: resolved.Digest, Platforms: resolved.Platforms}, resolved.KeyID, nil
}

// companion resolves a companion image at its own tag, or at tag when it names none.
func companion(ctx context.Context, reg *registry.Client, ref, tag string) (*catalog.Image, string, error) {
	if strings.Contains(ref, "@") {
		return nil, "", fmt.Errorf("companion image %q: name a tag, not a digest", ref)
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref, tag = ref[:i], ref[i+1:]
	}
	return image(ctx, reg, ref, tag)
}

func resolveChart(ctx context.Context, opts Options, reg *registry.Client, c descriptor.Chart) (*catalog.Chart, string, error) {
	chartName, version := c.Name, opts.ChartVersion
	if c.Path != "" {
		raw, err := readFile(opts.Dir, filepath.Join(c.Path, "Chart.yaml"))
		if err != nil {
			return nil, "", err
		}
		var meta struct{ Name, Version string }
		if err := yaml.Unmarshal(raw, &meta); err != nil {
			return nil, "", fmt.Errorf("%s/Chart.yaml: %w", c.Path, err)
		}
		chartName = cmp.Or(chartName, meta.Name)
		version = cmp.Or(version, meta.Version)
	}
	if chartName == "" {
		return nil, "", nil
	}
	if version == "" {
		return nil, "", fmt.Errorf("chart %s has no version; give --chart-version", chartName)
	}
	repo, ok := strings.CutPrefix(strings.TrimSuffix(opts.ChartRepository, "/"), "oci://")
	if !ok {
		return nil, "", fmt.Errorf("chart repository %q must start with oci://", opts.ChartRepository)
	}
	ref := repo + "/" + chartName
	resolved, err := reg.Artifact(ctx, ref+":"+strings.ReplaceAll(version, "+", "_"))
	if err != nil {
		return nil, "", fmt.Errorf("chart %w", err)
	}
	if resolved.Version != version {
		return nil, "", fmt.Errorf("chart %s:%s records version %s in its configuration", ref, version, resolved.Version)
	}
	return &catalog.Chart{Ref: "oci://" + ref, Version: version, Digest: resolved.Digest}, resolved.KeyID, nil
}

func icon(dir, path string) (*catalog.Icon, error) {
	if path == "" {
		return nil, nil
	}
	types := map[string]string{".svg": "image/svg+xml", ".png": "image/png"}
	mediaType, ok := types[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return nil, fmt.Errorf("icon %q must be an .svg or .png file", path)
	}
	raw, err := readFile(dir, path)
	if err != nil {
		return nil, err
	}
	return &catalog.Icon{MediaType: mediaType, Data: base64.StdEncoding.EncodeToString(raw)}, nil
}

func operatorManifest(dir, path string) (*catalog.OperatorManifest, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := readFile(dir, path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	return &catalog.OperatorManifest{Path: path, SHA256: hex.EncodeToString(sum[:]), Content: string(raw)}, nil
}

// readFile reads a regular file at rel, which must resolve inside dir.
func readFile(dir, rel string) ([]byte, error) {
	path, err := rules.ResolveInside(dir, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", rel)
	}
	return os.ReadFile(path)
}

var (
	changesOpening = regexp.MustCompile("^```yaml ilm:changes[ \t]*$")
	fenceOpening   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	// changesMention matches a line that opens a fence naming ilm:changes,
	// after any indent, quote or list markers.
	changesMention = regexp.MustCompile("^[ \t>*+0-9.)-]*(?:`{3,}[^`]*|~{3,}.*)ilm:changes")
)

const changesError = "an ilm:changes block in the release notes does not open with ```yaml ilm:changes at the start of a line, or has no closing fence"

// changesBlockIndex returns the offsets of the ilm:changes block in notes: the
// start of its opening line, the start and end of its body, and the end of its
// closing line. A block shown inside another code fence is not the block. It
// returns nil when the notes hold none.
func changesBlockIndex(notes string) ([]int, error) {
	var found []int
	var other string // the fence of an open code block other than the changes block
	for start := 0; start < len(notes); {
		end := lineEnd(notes, start)
		line := strings.TrimRight(notes[start:end], "\r\n")
		switch {
		case other != "":
			if closesFence(line, other) {
				other = ""
			}
		case changesOpening.MatchString(line):
			if found != nil {
				return nil, errors.New("the release notes hold more than one ilm:changes block")
			}
			var err error
			if found, err = changesBlockAt(notes, start, end); err != nil {
				return nil, err
			}
			end = found[3]
		case changesMention.MatchString(line):
			return nil, errors.New(changesError)
		default:
			other = openingFence(line)
		}
		start = end
	}
	return found, nil
}

// openingFence returns the fence that line opens, "" when it opens none. The
// info string of a backtick fence holds no backtick.
func openingFence(line string) string {
	m := fenceOpening.FindStringSubmatch(line)
	if m == nil || m[1][0] == '`' && strings.Contains(line[len(m[0]):], "`") {
		return ""
	}
	return m[1]
}

// closesFence reports whether line closes a code block opened with fence: at
// most three spaces, the same character at least as many times, and nothing
// else but spaces and tabs.
func closesFence(line, fence string) bool {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	rest, ok := strings.CutPrefix(line[indent:], fence)
	return indent < 4 && ok && strings.Trim(strings.TrimLeft(rest, fence[:1]), " \t") == ""
}

// changesBlockAt returns the offsets of the ilm:changes block whose opening
// line runs from start to end.
func changesBlockAt(notes string, start, end int) ([]int, error) {
	closing := closingLine(notes, end)
	if closing < 0 {
		return nil, errors.New(changesError)
	}
	return []int{start, end, closing, lineEnd(notes, closing)}, nil
}

// closingLine returns the start of the first line from start on that closes
// the ilm:changes block, -1 when there is none.
func closingLine(notes string, start int) int {
	for start < len(notes) {
		end := lineEnd(notes, start)
		if closesFence(strings.TrimRight(notes[start:end], "\r\n"), "```") {
			return start
		}
		start = end
	}
	return -1
}

// lineEnd returns the offset after the line that begins at start, its newline
// included.
func lineEnd(notes string, start int) int {
	if i := strings.IndexByte(notes[start:], '\n'); i >= 0 {
		return start + i + 1
	}
	return len(notes)
}

// ParseNotes returns the release notes without their ilm:changes block, and
// the changes that block lists.
func ParseNotes(notes string) (string, []catalog.Change, error) {
	b, err := changesBlockIndex(notes)
	if err != nil {
		return "", nil, err
	}
	if b == nil {
		return trimBlankLines(notes), nil, nil
	}
	block := notes[b[1]:b[2]]
	if err := schemacheck.CheckDocuments([]byte(block), "ilm:changes block"); err != nil {
		return "", nil, err
	}
	dec := yaml.NewDecoder(strings.NewReader(block))
	dec.KnownFields(true)
	var changes []catalog.Change
	if err := dec.Decode(&changes); err != nil {
		return "", nil, fmt.Errorf("ilm:changes block: %w", err)
	}
	before, after := trimBlankLines(notes[:b[0]]), trimBlankLines(notes[b[3]:])
	if before == "" || after == "" {
		return before + after, changes, nil
	}
	return before + "\n\n" + after, changes, nil
}

// trimBlankLines removes the blank lines at the start of s and the white space
// at its end, keeping the indentation of its first line.
func trimBlankLines(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	for {
		line, rest, _ := strings.Cut(s, "\n")
		if strings.TrimSpace(line) != "" {
			return strings.TrimRightFunc(s, unicode.IsSpace)
		}
		s = rest
	}
}

// Encode writes m as YAML and refuses a manifest that does not validate.
func Encode(m *catalog.ReleaseManifest) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	violations, err := catalog.ValidateReleaseManifest(buf.Bytes())
	if err != nil {
		return nil, err
	}
	if len(violations) > 0 {
		msgs := make([]string, len(violations))
		for i, v := range violations {
			msgs[i] = fmt.Sprintf("%s: %s", v.Path, v.Message)
		}
		return nil, fmt.Errorf("the release manifest is not valid:\n  %s", strings.Join(msgs, "\n  "))
	}
	if buf.Len() > catalog.MaxFileSize {
		return nil, fmt.Errorf("the release manifest is %d bytes; a catalog file holds at most %d", buf.Len(), catalog.MaxFileSize)
	}
	return buf.Bytes(), nil
}
