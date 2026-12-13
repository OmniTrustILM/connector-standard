package catalog

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/OmniTrustILM/connector-standard/internal/gitsource"
	"github.com/OmniTrustILM/connector-standard/internal/schemacheck"
)

const (
	// IndexFile is the index's path inside a catalog.
	IndexFile = "index.json"
	// BundleSuffix names the signature bundle of a file: <file>.sigstore.json.
	BundleSuffix = ".sigstore.json"

	apiVersion    = "catalog.otilm.com/v1"
	keyListFile   = "keys/keys.yaml"
	productsDir   = "products"
	publishersDir = "publishers"
	keysDir       = "keys"
	lifecycleAct  = "lifecycle"
)

// problems collects every reason a catalog is refused, each naming its file.
type problems []error

// violationFormat reports a schema violation as its path and message.
const violationFormat = "%s: %s"

func (p *problems) add(file, format string, a ...any) {
	*p = append(*p, fmt.Errorf("%s: %s", file, fmt.Sprintf(format, a...)))
}

func (p problems) err() error { return errors.Join(p...) }

// MaxFileSize is the largest file of a catalog, in bytes.
const MaxFileSize = 4 << 20

// readRegular reads rel inside root and refuses anything but a regular file
// of at most MaxFileSize bytes.
func readRegular(root *os.Root, rel string) ([]byte, error) {
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFileSize {
		return nil, fmt.Errorf("larger than %d bytes", MaxFileSize)
	}
	return data, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// loadRecord reads, validates and decodes rel. On failure it adds the reasons
// to p and returns nil.
func loadRecord[T any](p *problems, root *os.Root, rel string, validate func([]byte) ([]Violation, error), parse func([]byte) (*T, error)) (*T, string) {
	raw, err := readRegular(root, rel)
	if err != nil {
		p.add(rel, "%v", err)
		return nil, ""
	}
	violations, err := validate(raw)
	if err != nil {
		p.add(rel, "%v", err)
		return nil, ""
	}
	for _, v := range violations {
		p.add(rel, violationFormat, v.Path, v.Message)
	}
	if len(violations) > 0 {
		return nil, ""
	}
	record, err := parse(raw)
	if err != nil {
		p.add(rel, "%v", err)
		return nil, ""
	}
	return record, sha256Hex(raw)
}

type release struct {
	manifest *ReleaseManifest
	version  *semver.Version
	entry    IndexRelease
}

type advisory struct {
	advisory *Advisory
	entry    IndexAdvisory
}

type product struct {
	releases   []release
	advisories []advisory
}

type indexBuilder struct {
	root       *os.Root
	p          problems
	catalog    *Catalog
	publishers map[string]*Publisher
	signers    map[string][]string
	consent    map[string]bool
	products   map[[2]string]*product
	// based holds the SHA-256 of every release of the previous index by path.
	based map[string]string
}

// BuildIndex reads the catalog in dir and returns the index it describes and
// whether that differs from the index.json in dir. The previous index is base,
// or the index.json in dir when base is nil: the new index must keep what
// immutable requires of it, and the serial is its serial, increased by one when
// anything else changed.
func BuildIndex(dir string, base []byte) ([]byte, bool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, false, err
	}
	defer root.Close()
	existing, err := readRegular(root, IndexFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false, fmt.Errorf("%s: %w", IndexFile, err)
	}
	if base == nil {
		base = existing
	}
	previous, err := previousIndex(base)
	if err != nil {
		return nil, false, err
	}
	b := &indexBuilder{root: root, publishers: map[string]*Publisher{}, signers: map[string][]string{}, products: map[[2]string]*product{}}
	b.catalog, _ = loadRecord(&b.p, root, "catalog.yaml", ValidateCatalog, ParseCatalog)
	if b.catalog != nil && previous != nil && b.catalog.Visibility != previous.Visibility {
		b.p.add("catalog.yaml", "visibility %s differs from %s in the base index", b.catalog.Visibility, previous.Visibility)
	}
	if previous != nil {
		b.based, _ = entriesByPath(previous)
	}
	index := &Index{APIVersion: apiVersion, Kind: "CatalogIndex", Serial: 1}
	index.Keys = b.keys()
	index.Publishers = b.readPublishers()
	b.readConsent()
	b.readProducts()
	index.Products = b.indexProducts()
	if err := b.p.err(); err != nil {
		return nil, false, err
	}
	index.Catalog, index.Visibility = b.catalog.Name, b.catalog.Visibility
	return serialize(index, previous, base, existing)
}

// previousIndex validates and decodes base, the previous index; a nil base
// has none.
func previousIndex(base []byte) (*Index, error) {
	if base == nil {
		return nil, nil
	}
	const name = "base " + IndexFile
	violations, err := ValidateIndex(base)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	var p problems
	for _, v := range violations {
		p.add(name, violationFormat, v.Path, v.Message)
	}
	if err := p.err(); err != nil {
		return nil, err
	}
	previous, err := ParseIndex(base)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return previous, nil
}

// canonicalRepository returns the repository URL as release-manifest records
// it, or raw when it is not a repository URL.
func canonicalRepository(raw string) string {
	if u, err := gitsource.RepositoryURL(raw); err == nil {
		return u
	}
	return raw
}

// sameRepository reports whether a repository URL names the same repository
// as raw.
func sameRepository(raw string) func(string) bool {
	repository := canonicalRepository(raw)
	return func(r string) bool { return canonicalRepository(r) == repository }
}

func (b *indexBuilder) keys() []IndexKey {
	list, _ := loadRecord(&b.p, b.root, keyListFile, ValidateKeyList, ParseKeyList)
	if list == nil {
		return nil
	}
	var out []IndexKey
	seen := map[string]string{}
	listed := map[string]bool{}
	for _, k := range list.Keys {
		rel := keysDir + "/" + k.ID + ".pub"
		listed[rel] = true
		if slices.ContainsFunc(out, func(e IndexKey) bool { return e.ID == k.ID }) {
			b.p.add(keyListFile, "key %s is listed twice", k.ID)
			continue
		}
		raw, err := readRegular(b.root, rel)
		var fingerprint string
		if err == nil {
			fingerprint, err = fingerprintPEM(raw)
		}
		if err != nil {
			b.p.add(rel, "%v", err)
			continue
		}
		if first, ok := seen[fingerprint]; ok {
			b.p.add(rel, "the same key as %s", first)
			continue
		}
		seen[fingerprint] = k.ID
		out = append(out, IndexKey{ID: k.ID, Path: rel, SHA256: sha256Hex(raw), ValidFrom: k.ValidFrom, ValidUntil: k.ValidUntil, Revoked: k.Revoked})
	}
	refuseUnlisted(b.root, &b.p, keysDir, listed, keyListFile)
	slices.SortFunc(out, func(a, b IndexKey) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// listDir returns the files directly in dir, leaving out signature bundles. A
// missing dir has no files; a subdirectory is a problem.
func (b *indexBuilder) listDir(dir string) []string {
	entries, err := fs.ReadDir(b.root.FS(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		b.p.add(dir, "%v", err)
		return nil
	}
	var out []string
	for _, e := range entries {
		rel := dir + "/" + e.Name()
		switch {
		case e.IsDir():
			b.p.add(rel, "unexpected directory")
		case strings.HasSuffix(e.Name(), BundleSuffix):
			b.checkBundle(rel)
		default:
			out = append(out, rel)
		}
	}
	return out
}

func (b *indexBuilder) checkBundle(rel string) {
	if info, err := b.root.Lstat(rel); err != nil || !info.Mode().IsRegular() {
		b.p.add(rel, "not a regular file")
		return
	}
	file := strings.TrimSuffix(rel, BundleSuffix)
	if info, err := b.root.Lstat(file); err != nil || !info.Mode().IsRegular() || strings.HasSuffix(file, BundleSuffix) {
		b.p.add(rel, "a signature bundle without its file")
	}
}

func (b *indexBuilder) readPublishers() []IndexPublisher {
	var out []IndexPublisher
	for _, rel := range b.listDir(publishersDir) {
		record, sum := loadRecord(&b.p, b.root, rel, ValidatePublisher, ParsePublisher)
		if record == nil {
			continue
		}
		if rel != publishersDir+"/"+record.Publisher+".yaml" {
			b.p.add(rel, "publisher %s must be in %s/%s.yaml", record.Publisher, publishersDir, record.Publisher)
			continue
		}
		b.publishers[record.Publisher] = record
		for _, key := range record.Keys {
			if fingerprint, err := fingerprintPEM([]byte(key)); err == nil {
				b.signers[record.Publisher] = append(b.signers[record.Publisher], fingerprint)
			}
		}
		out = append(out, IndexPublisher{Publisher: record.Publisher, Path: rel, SHA256: sum})
	}
	return out
}

func (b *indexBuilder) readConsent() {
	if b.catalog == nil || b.catalog.Visibility != "public" {
		return
	}
	b.consent = map[string]bool{}
	if _, err := b.root.Lstat("consent.yaml"); errors.Is(err, fs.ErrNotExist) {
		return
	}
	list, _ := loadRecord(&b.p, b.root, "consent.yaml", ValidateConsentList, ParseConsentList)
	if list == nil {
		return
	}
	for _, e := range list.Entries {
		b.consent[canonicalRepository(e.Repository)] = true
	}
}

func (b *indexBuilder) readProducts() {
	err := fs.WalkDir(b.root.FS(), productsDir, func(rel string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && rel == productsDir {
			return fs.SkipDir
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(rel, BundleSuffix) {
			b.checkBundle(rel)
			return nil
		}
		if !d.Type().IsRegular() {
			b.p.add(rel, "not a regular file")
			return nil
		}
		parts := strings.Split(rel, "/")
		if len(parts) != 5 || path.Ext(rel) != ".yaml" {
			b.p.add(rel, "not a release manifest or advisory: expected %s/<publisher>/<id>/releases/<version>.yaml or advisories/<number>.yaml", productsDir)
			return nil
		}
		switch parts[3] {
		case "releases":
			b.readRelease(rel, parts[1], parts[2], strings.TrimSuffix(parts[4], ".yaml"))
		case "advisories":
			b.readAdvisory(rel, parts[1], parts[2], strings.TrimSuffix(parts[4], ".yaml"))
		default:
			b.p.add(rel, "%s is neither releases nor advisories", parts[3])
		}
		return nil
	})
	if err != nil {
		b.p.add(productsDir, "%v", err)
	}
}

func (b *indexBuilder) product(publisher, id string) *product {
	key := [2]string{publisher, id}
	if b.products[key] == nil {
		b.products[key] = &product{}
	}
	return b.products[key]
}

func (b *indexBuilder) readRelease(rel, publisher, id, version string) {
	m, sum := loadRecord(&b.p, b.root, rel, ValidateReleaseManifest, ParseReleaseManifest)
	if m == nil {
		return
	}
	if m.Publisher != publisher || m.ID != id || m.Version != version {
		b.p.add(rel, "the manifest is %s/%s %s, which does not match its path", m.Publisher, m.ID, m.Version)
		return
	}
	record := b.publishers[publisher]
	switch {
	case record == nil:
		b.p.add(rel, "publisher %s has no record in %s/", publisher, publishersDir)
		return
	case !b.fromPublisherRepository(rel, m, record):
		return
	case b.consent != nil && m.Source.Visibility != "public" && !b.consent[canonicalRepository(m.Source.Repository)]:
		b.p.add(rel, "repository %s is %s and has no entry in consent.yaml", m.Source.Repository, m.Source.Visibility)
		return
	case !b.signedByPublisher(rel, m, record):
		return
	}
	p := b.product(publisher, id)
	p.releases = append(p.releases, release{manifest: m, version: semver.MustParse(version), entry: IndexRelease{Version: version, Path: rel, SHA256: sum}})
}

func (b *indexBuilder) listedBefore(rel string) bool {
	_, ok := b.based[rel]
	return ok
}

// fromPublisherRepository reports whether the source repository of m is one
// of its publisher's record, or a retired one for a release the previous index
// lists, adding a problem when it is not.
func (b *indexBuilder) fromPublisherRepository(rel string, m *ReleaseManifest, record *Publisher) bool {
	listed := sameRepository(m.Source.Repository)
	retired := func(r RetiredRepository) bool { return listed(r.Repository) }
	switch {
	case slices.ContainsFunc(record.Repositories, listed):
		return true
	case !slices.ContainsFunc(record.RetiredRepositories, retired):
		b.p.add(rel, "repository %s is not listed for publisher %s", m.Source.Repository, m.Publisher)
	case !b.listedBefore(rel):
		b.p.add(rel, "repository %s is retired for publisher %s", m.Source.Repository, m.Publisher)
	default:
		return true
	}
	return false
}

// signedByPublisher reports whether every signature of m is by a key of its
// publisher's record, or by a retired one for a release the previous index
// lists, adding a problem for each that is not.
func (b *indexBuilder) signedByPublisher(rel string, m *ReleaseManifest, record *Publisher) bool {
	ok := true
	check := func(keyID string, at ...string) {
		if reason := b.signerProblem(rel, keyID, record); reason != "" {
			b.p.add(rel, "%s: %s %s publisher %s", schemacheck.Pointer(at...), keyID, reason, m.Publisher)
			ok = false
		}
	}
	if s := m.Signatures.Image; s != nil {
		check(s.KeyID, "signatures", "image", "keyId")
	}
	if s := m.Signatures.Chart; s != nil {
		check(s.KeyID, "signatures", "chart", "keyId")
	}
	for i, s := range m.Signatures.CompanionImages {
		check(s.KeyID, "signatures", "companionImages", strconv.Itoa(i), "keyId")
	}
	return ok
}

// signerProblem returns why keyID may not sign the release rel of record, or
// "" when it may.
func (b *indexBuilder) signerProblem(rel, keyID string, record *Publisher) string {
	retired := func(k RetiredKey) bool { return k.ID == keyID }
	switch {
	case slices.Contains(b.signers[record.Publisher], keyID):
		return ""
	case !slices.ContainsFunc(record.RetiredKeys, retired):
		return "is not a key of"
	case !b.listedBefore(rel):
		return "is a retired key of"
	}
	return ""
}

func (b *indexBuilder) readAdvisory(rel, publisher, id, number string) {
	a, sum := loadRecord(&b.p, b.root, rel, ValidateAdvisory, ParseAdvisory)
	if a == nil {
		return
	}
	if a.Publisher != publisher || a.ID != id || fmt.Sprint(a.Number) != number {
		b.p.add(rel, "the advisory is %s/%s number %d, which does not match its path", a.Publisher, a.ID, a.Number)
		return
	}
	p := b.product(publisher, id)
	p.advisories = append(p.advisories, advisory{advisory: a, entry: IndexAdvisory{Number: a.Number, Revision: a.Revision, Path: rel, SHA256: sum}})
}

func (b *indexBuilder) indexProducts() []IndexProduct {
	var out []IndexProduct
	for key, p := range b.products {
		if len(p.releases) == 0 {
			b.p.add(path.Join(productsDir, key[0], key[1]), "advisories without a release")
			continue
		}
		out = append(out, b.indexProduct(key[0], key[1], p))
	}
	slices.SortFunc(out, func(a, b IndexProduct) int {
		return cmp.Or(strings.Compare(a.Publisher, b.Publisher), strings.Compare(a.ID, b.ID))
	})
	return out
}

func (b *indexBuilder) indexProduct(publisher, id string, p *product) IndexProduct {
	slices.SortFunc(p.releases, func(a, b release) int { return a.version.Compare(b.version) })
	slices.SortFunc(p.advisories, func(a, b advisory) int { return cmp.Compare(a.entry.Number, b.entry.Number) })
	newest := p.releases[len(p.releases)-1]
	metadata, _ := newest.manifest.Descriptor["metadata"].(map[string]any)
	out := IndexProduct{Publisher: publisher, ID: id}
	out.Name, _ = metadata["name"].(string)
	out.Lifecycle, _ = metadata["lifecycle"].(string)
	out.ReplacedBy, _ = metadata["replacedBy"].(string)
	if record := b.publishers[publisher]; record != nil {
		out.Support = record.Support
	}
	for _, r := range p.releases {
		out.Releases = append(out.Releases, r.entry)
	}
	for _, a := range p.advisories {
		out.Advisories = append(out.Advisories, a.entry)
		if action := a.advisory.Action; action.Type == lifecycleAct && affects(a.advisory, newest.version) {
			out.Lifecycle = action.Lifecycle
			out.ReplacedBy = action.ReplacedBy
		}
	}
	out.Tombstone = out.Lifecycle == "retired"
	return out
}

// affects reports whether version is in the range a affects.
func affects(a *Advisory, version *semver.Version) bool {
	c, err := semver.NewConstraint(a.Affects)
	if err != nil {
		return false
	}
	c.IncludePrerelease = true
	return c.Check(version)
}

// serialize encodes index with the serial of previous, decoded from base, or
// the next serial when the rest of the content differs from it. The result is
// validated, and reported changed when it differs from existing, the
// index.json in the catalog.
func serialize(index, previous *Index, base, existing []byte) ([]byte, bool, error) {
	out, err := encodeAfter(index, previous, base)
	if err != nil {
		return nil, false, err
	}
	if err := checkSize(out); err != nil {
		return nil, false, err
	}
	violations, err := ValidateIndex(out)
	if err != nil {
		return nil, false, err
	}
	var p problems
	for _, v := range violations {
		p.add(IndexFile, violationFormat, v.Path, v.Message)
	}
	if err := p.err(); err != nil {
		return nil, false, err
	}
	return out, !bytes.Equal(out, existing), nil
}

// encodeAfter encodes index as the successor of previous, decoded from base;
// previous may be nil.
func encodeAfter(index, previous *Index, base []byte) ([]byte, error) {
	if previous == nil {
		return encodeIndex(index)
	}
	if err := immutable(previous, index); err != nil {
		return nil, err
	}
	index.Serial = max(previous.Serial, 1)
	out, err := encodeIndex(index)
	if err != nil || bytes.Equal(out, base) {
		return out, err
	}
	index.Serial = previous.Serial + 1
	return encodeIndex(index)
}

// checkSize refuses an index that a reader would refuse as too large.
func checkSize(out []byte) error {
	if len(out) > MaxFileSize {
		return fmt.Errorf("%s: larger than %d bytes", IndexFile, MaxFileSize)
	}
	return nil
}

// immutable refuses a release of previous that index changes or leaves out,
// and an advisory of previous that index leaves out, lists with a lower
// revision, or changes without a new revision.
func immutable(previous, index *Index) error {
	releases, advisories := entriesByPath(index)
	var p problems
	for _, product := range previous.Products {
		for _, r := range product.Releases {
			switch sum, ok := releases[r.Path]; {
			case !ok:
				p.add(r.Path, "removed since the base index")
			case sum != r.SHA256:
				p.add(r.Path, "changed since the base index")
			}
		}
		for _, a := range product.Advisories {
			switch current, ok := advisories[a.Path]; {
			case !ok:
				p.add(a.Path, "removed since the base index")
			case current.Revision < a.Revision:
				p.add(a.Path, "revision %d is lower than revision %d in the base index", current.Revision, a.Revision)
			case current.Revision == a.Revision && current.SHA256 != a.SHA256:
				p.add(a.Path, "changed without a new revision since the base index")
			}
		}
	}
	return p.err()
}

// entriesByPath returns the SHA-256 of every release and the entry of every
// advisory in index, keyed by path.
func entriesByPath(index *Index) (map[string]string, map[string]IndexAdvisory) {
	releases := map[string]string{}
	advisories := map[string]IndexAdvisory{}
	for _, p := range index.Products {
		for _, r := range p.Releases {
			releases[r.Path] = r.SHA256
		}
		for _, a := range p.Advisories {
			advisories[a.Path] = a
		}
	}
	return releases, advisories
}

func encodeIndex(index *Index) ([]byte, error) {
	out, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}
