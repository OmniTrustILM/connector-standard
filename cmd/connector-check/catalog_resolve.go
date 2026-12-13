package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/registry"
)

func runCatalogResolve(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fset := newFlagSet("catalog resolve", stderr)
	basePath := fset.String("base", "", "index.json of the protected base: only releases it does not list are resolved")
	pos, ok := parseFlags(fset, args)
	if !ok {
		return exitUsage
	}
	if len(pos) != 1 {
		return fail(stderr, "catalog resolve takes exactly one catalog directory")
	}
	if err := requireDir(pos[0]); err != nil {
		return fail(stderr, "%v", err)
	}
	listed, err := baseReleases(*basePath)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	root, err := os.OpenRoot(pos[0])
	if err != nil {
		return fail(stderr, "%v", err)
	}
	defer root.Close()
	releases, err := releaseManifests(root.FS())
	if err != nil {
		return fail(stderr, "%v", err)
	}
	var problems []error
	resolved := 0
	for _, rel := range releases {
		if listed[rel] {
			continue
		}
		problems = append(problems, resolveRelease(ctx, root, rel, stderr)...)
		resolved++
	}
	if len(problems) > 0 {
		fmt.Fprintf(stderr, "connector-check: %v\n", errors.Join(problems...))
		return exitFindings
	}
	noun := "releases"
	if resolved == 1 {
		noun = "release"
	}
	fmt.Fprintf(stdout, "%d %s resolved\n", resolved, noun)
	return exitOK
}

// releaseManifests lists products/*/*/releases/*.yaml in fsys. Unlike fs.Glob
// it fails on a directory it cannot read.
func releaseManifests(fsys fs.FS) ([]string, error) {
	var out []string
	err := fs.WalkDir(fsys, "products", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "products" && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if ok, _ := path.Match("products/*/*/releases/*.yaml", p); ok && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// baseReleases returns the release paths the index at file lists, none when
// file is empty.
func baseReleases(file string) (map[string]bool, error) {
	out := map[string]bool{}
	if file == "" {
		return out, nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	index, err := catalog.ParseIndex(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	for _, p := range index.Products {
		for _, r := range p.Releases {
			out[r.Path] = true
		}
	}
	return out, nil
}

// resolveRelease checks that every image and chart the manifest rel lists is
// in the registry at its digest, signed by a key of the publisher's record
// whose id the manifest records. An artifact signed by a retired key of the
// record is skipped with a note to stderr.
func resolveRelease(ctx context.Context, root *os.Root, rel string, stderr io.Writer) []error {
	raw, err := fs.ReadFile(root.FS(), rel)
	if err != nil {
		return []error{fmt.Errorf("%s: %w", rel, err)}
	}
	m, err := catalog.ParseReleaseManifest(raw)
	if err != nil {
		return []error{fmt.Errorf("%s: %w", rel, err)}
	}
	keys, retired, err := publisherKeys(root, m.Publisher)
	if err != nil {
		return []error{fmt.Errorf("%s: %w", rel, err)}
	}
	r := &resolver{keys: keys, retired: retired, rel: rel, stderr: stderr}
	if img := m.Artifacts.Image; img != nil {
		r.image(ctx, "/artifacts/image", "/signatures/image/keyId", *img, keyID(m.Signatures.Image))
	}
	for i, c := range m.Artifacts.CompanionImages {
		at := fmt.Sprintf("/artifacts/companionImages/%d", i)
		j := slices.IndexFunc(m.Signatures.CompanionImages, func(s catalog.CompanionSignature) bool { return s.Name == c.Name })
		keyAt, recorded := "/signatures/companionImages", ""
		if j >= 0 {
			keyAt, recorded = fmt.Sprintf("/signatures/companionImages/%d/keyId", j), m.Signatures.CompanionImages[j].KeyID
		}
		r.image(ctx, at, keyAt, c.Image, recorded)
	}
	if c := m.Artifacts.Chart; c != nil {
		r.chart(ctx, *c, keyID(m.Signatures.Chart))
	}
	return r.problems
}

func keyID(s *catalog.Signature) string {
	if s == nil {
		return ""
	}
	return s.KeyID
}

// publisherKeys reads the keys and the ids of the retired keys of
// publishers/<publisher>.yaml in root.
func publisherKeys(root *os.Root, publisher string) ([]registry.Key, map[string]bool, error) {
	rel := path.Join("publishers", publisher+".yaml")
	raw, err := fs.ReadFile(root.FS(), rel)
	if err != nil {
		return nil, nil, err
	}
	record, err := catalog.ParsePublisher(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", rel, err)
	}
	keys := make([]registry.Key, 0, len(record.Keys))
	for i, pem := range record.Keys {
		k, err := registry.ParseKey([]byte(pem))
		if err != nil {
			return nil, nil, fmt.Errorf("%s: /keys/%d: %w", rel, i, err)
		}
		keys = append(keys, k)
	}
	retired := make(map[string]bool, len(record.RetiredKeys))
	for _, k := range record.RetiredKeys {
		retired[k.ID] = true
	}
	return keys, retired, nil
}

type resolver struct {
	keys     []registry.Key
	retired  map[string]bool
	rel      string
	stderr   io.Writer
	problems []error
}

func (r *resolver) add(at, format string, a ...any) {
	r.problems = append(r.problems, fmt.Errorf("%s: %s: %s", r.rel, at, fmt.Sprintf(format, a...)))
}

// client returns a registry client that verifies with the publisher's key
// whose id the manifest records, nil when the publisher has no such key or
// has retired it.
func (r *resolver) client(keyAt, recorded string) *registry.Client {
	if r.retired[recorded] {
		fmt.Fprintf(r.stderr, "connector-check: %s: %s: retired key %s, not verified\n", r.rel, keyAt, recorded)
		return nil
	}
	i := slices.IndexFunc(r.keys, func(k registry.Key) bool { return k.ID == recorded })
	if i < 0 {
		r.add(keyAt, "%q is not a key of the publisher", recorded)
		return nil
	}
	return registry.New(r.keys[i : i+1])
}

func (r *resolver) image(ctx context.Context, at, keyAt string, img catalog.Image, recorded string) {
	client := r.client(keyAt, recorded)
	if client == nil {
		return
	}
	got, err := client.Image(ctx, img.Ref+"@"+img.Digest)
	if err != nil {
		r.add(at, "%v", err)
		return
	}
	if !samePlatforms(img.Platforms, got.Platforms) {
		r.add(at+"/platforms", "the registry reports %s", formatPlatforms(got.Platforms))
	}
}

func (r *resolver) chart(ctx context.Context, c catalog.Chart, recorded string) {
	repo, ok := strings.CutPrefix(c.Ref, "oci://")
	if !ok {
		r.add("/artifacts/chart/ref", "%q does not start with oci://", c.Ref)
		return
	}
	client := r.client("/signatures/chart/keyId", recorded)
	if client == nil {
		return
	}
	got, err := client.Artifact(ctx, repo+"@"+c.Digest)
	if err != nil {
		r.add("/artifacts/chart", "%v", err)
		return
	}
	if got.Version != c.Version {
		r.add("/artifacts/chart/version", "the chart's version is %s", got.Version)
	}
}

func samePlatforms(a, b []catalog.Platform) bool {
	return slices.Equal(sortedPlatforms(a), sortedPlatforms(b))
}

func sortedPlatforms(ps []catalog.Platform) []catalog.Platform {
	return slices.SortedFunc(slices.Values(ps), func(p, q catalog.Platform) int {
		return cmp.Or(cmp.Compare(p.OS, q.OS), cmp.Compare(p.Arch, q.Arch), cmp.Compare(p.Variant, q.Variant), cmp.Compare(p.Digest, q.Digest))
	})
}

func formatPlatforms(ps []catalog.Platform) string {
	out := make([]string, 0, len(ps))
	for _, p := range sortedPlatforms(ps) {
		out = append(out, p.Name()+"@"+p.Digest)
	}
	return strings.Join(out, ", ")
}
