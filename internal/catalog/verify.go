package catalog

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	_ "crypto/sha512" // registers SHA-384 and SHA-512 for P-384 and P-521 bundle signatures
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

const bundleMediaType = "application/vnd.dev.sigstore.bundle.v0.3+json"

// digestAlgorithms maps the message digest algorithms a bundle may name to
// their hash.
var digestAlgorithms = map[string]crypto.Hash{
	"SHA2_256": crypto.SHA256,
	"SHA2_384": crypto.SHA384,
	"SHA2_512": crypto.SHA512,
}

// messageSignature is the content of a cosign sign-blob bundle that
// verification reads.
type messageSignature struct {
	MessageDigest struct {
		Algorithm string `json:"algorithm"`
		Digest    []byte `json:"digest"`
	} `json:"messageDigest"`
	Signature []byte `json:"signature"`
}

// verifyBlob checks that bundle is a cosign sign-blob bundle by key over data:
// its content is a message signature and nothing else. A transparency log
// entry in the bundle is ignored.
func verifyBlob(key *ecdsa.PublicKey, data, bundle []byte) error {
	var b map[string]json.RawMessage
	if err := json.Unmarshal(bundle, &b); err != nil {
		return fmt.Errorf("not a signature bundle: %w", err)
	}
	var mediaType string
	if err := json.Unmarshal(b["mediaType"], &mediaType); err != nil || mediaType != bundleMediaType {
		return fmt.Errorf("bundle media type is not %s", bundleMediaType)
	}
	if _, ok := b["dsseEnvelope"]; ok || b["messageSignature"] == nil {
		return errors.New("the bundle content is not a message signature alone")
	}
	var msg messageSignature
	if err := json.Unmarshal(b["messageSignature"], &msg); err != nil {
		return fmt.Errorf("message signature: %w", err)
	}
	h, ok := digestAlgorithms[msg.MessageDigest.Algorithm]
	if !ok {
		return fmt.Errorf("message digest algorithm %q is not supported", msg.MessageDigest.Algorithm)
	}
	hasher := h.New()
	hasher.Write(data)
	sum := hasher.Sum(nil)
	if !bytes.Equal(msg.MessageDigest.Digest, sum) {
		return errors.New("the bundle signs other content")
	}
	if !ecdsa.VerifyASN1(key, sum, msg.Signature) {
		return errors.New("the signature does not verify")
	}
	return nil
}

// signingKey is a key listed in the index; unusable says why it may not sign
// at the verification time, nil when it may.
type signingKey struct {
	id, path string
	data     []byte
	pub      *ecdsa.PublicKey
	unusable error
}

func keyState(k IndexKey, now time.Time) error {
	from, _ := time.Parse(time.RFC3339, k.ValidFrom)
	if now.Before(from) {
		return fmt.Errorf("is not valid before %s", k.ValidFrom)
	}
	if k.ValidUntil != "" {
		if until, _ := time.Parse(time.RFC3339, k.ValidUntil); !now.Before(until) {
			return fmt.Errorf("expired at %s", k.ValidUntil)
		}
	}
	if k.Revoked != nil {
		return fmt.Errorf("was revoked on %s: %s", k.Revoked.Date, k.Revoked.Reason)
	}
	return nil
}

// checkSigned checks the bundle of rel against data with keys. A key that
// signed it but may not sign is named in the error.
func checkSigned(root *os.Root, rel string, data []byte, keys []signingKey) error {
	bundle, err := readRegular(root, rel+BundleSuffix)
	if err != nil {
		return fmt.Errorf("signature bundle: %w", err)
	}
	var unusable error
	for _, k := range keys {
		if verifyBlob(k.pub, data, bundle) != nil {
			continue
		}
		if k.unusable == nil {
			return nil
		}
		unusable = fmt.Errorf("signed with key %s, which %w", k.id, k.unusable)
	}
	if unusable != nil {
		return unusable
	}
	return errors.New("the signature does not verify with any key listed in the index")
}

type verifier struct {
	root    *os.Root
	p       problems
	listed  map[string]bool
	support map[string]string
}

// Verify checks the signed catalog in dir at the time now: the index is
// signed with one of trusted, which the index lists and which is valid at
// now; every listed file has its sha256 and is signed with a listed key valid
// at now; every release and advisory is at its canonical path and holds the
// record its index entry names; every product has the support level of its
// publisher's record; and no file under products/, keys/ or
// publishers/ is unlisted. Nothing the index lists is read before its
// signature verifies with one of trusted.
func Verify(dir string, trusted []*ecdsa.PublicKey, now time.Time) (*Index, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := readRegular(root, IndexFile)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", IndexFile, err)
	}
	v := &verifier{root: root, listed: map[string]bool{}, support: map[string]string{}}
	violations, err := ValidateIndex(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", IndexFile, err)
	}
	for _, violation := range violations {
		v.p.add(IndexFile, "%s: %s", violation.Path, violation.Message)
	}
	if len(violations) > 0 {
		return nil, v.p.err()
	}
	index, err := ParseIndex(raw)
	if err != nil {
		return nil, err
	}
	if err := authentic(root, raw, trusted); err != nil {
		v.p.add(IndexFile, "%v", err)
		return index, v.p.err()
	}
	keys := v.keys(index, now)
	var anchors []signingKey
	for _, k := range keys {
		if containsKey(trusted, k.pub) {
			anchors = append(anchors, k)
		}
	}
	if err := checkSigned(root, IndexFile, raw, anchors); err != nil {
		v.p.add(IndexFile, "%v (the index must be signed with a --key it lists)", err)
	}
	for _, k := range keys {
		v.checkSigned(k.path, k.data, keys)
	}
	for _, f := range listedFiles(index) {
		if data := v.read(f.Path, f.SHA256); data != nil {
			v.checkSigned(f.Path, data, keys)
			v.checkIdentity(f, data)
		}
	}
	v.checkSupport(index)
	v.unlisted()
	return index, v.p.err()
}

// authentic reports whether the bundle of the index verifies with one of
// trusted, before anything the index lists is read.
func authentic(root *os.Root, raw []byte, trusted []*ecdsa.PublicKey) error {
	bundle, err := readRegular(root, IndexFile+BundleSuffix)
	if err != nil {
		return fmt.Errorf("signature bundle: %w", err)
	}
	for _, k := range trusted {
		if verifyBlob(k, raw, bundle) == nil {
			return nil
		}
	}
	return errors.New("the signature does not verify with any --key")
}

func containsKey(keys []*ecdsa.PublicKey, key *ecdsa.PublicKey) bool {
	for _, k := range keys {
		if k.Equal(key) {
			return true
		}
	}
	return false
}

// keys reads the listed keys whose file is intact. A key listed again under
// another id is refused.
func (v *verifier) keys(index *Index, now time.Time) []signingKey {
	var out []signingKey
	for _, k := range index.Keys {
		data := v.read(k.Path, k.SHA256)
		if data == nil {
			continue
		}
		pub, err := ParsePublicKey(data)
		if err != nil {
			v.p.add(k.Path, "%v", err)
			continue
		}
		if i := slices.IndexFunc(out, func(s signingKey) bool { return s.pub.Equal(pub) }); i >= 0 {
			v.p.add(k.Path, "the same key as %s", out[i].id)
			continue
		}
		out = append(out, signingKey{id: k.ID, path: k.Path, data: data, pub: pub, unusable: keyState(k, now)})
	}
	return out
}

// listedFile is a file the index lists: want is the identity the index gives
// it, canonical the path that identity belongs at, and identity reads the
// identity of its content.
type listedFile struct {
	Path, SHA256    string
	want, canonical string
	identity        func([]byte) (string, error)
}

// listedFiles returns every file the index lists except the keys.
func listedFiles(index *Index) []listedFile {
	var out []listedFile
	for _, p := range index.Publishers {
		canonical := path.Join(publishersDir, p.Publisher+".yaml")
		out = append(out, listedFile{p.Path, p.SHA256, publisherIdentity(p.Publisher), canonical, publisherIdentityOf})
	}
	for _, p := range index.Products {
		for _, r := range p.Releases {
			canonical := path.Join(productsDir, p.Publisher, p.ID, "releases", r.Version+".yaml")
			out = append(out, listedFile{r.Path, r.SHA256, releaseIdentity(p.Publisher, p.ID, r.Version), canonical, manifestIdentity})
		}
		for _, a := range p.Advisories {
			canonical := path.Join(productsDir, p.Publisher, p.ID, "advisories", strconv.Itoa(a.Number)+".yaml")
			out = append(out, listedFile{a.Path, a.SHA256, advisoryIdentity(p.Publisher, p.ID, a.Number, a.Revision), canonical, advisoryIdentityOf})
		}
	}
	return out
}

// checkSupport checks that every product has the support level of its
// publisher's record, as read from the verified records.
func (v *verifier) checkSupport(index *Index) {
	for _, p := range index.Products {
		support, ok := v.support[p.Publisher]
		switch {
		case !ok && !slices.ContainsFunc(index.Publishers, func(e IndexPublisher) bool { return e.Publisher == p.Publisher }):
			v.p.add(IndexFile, "product %s/%s has no publisher record", p.Publisher, p.ID)
		case ok && support != p.Support:
			v.p.add(IndexFile, "product %s/%s has support %s, publisher %s has %s", p.Publisher, p.ID, p.Support, p.Publisher, support)
		}
	}
}

func publisherIdentity(publisher string) string {
	return "publisher " + publisher
}

func releaseIdentity(publisher, id, version string) string {
	return fmt.Sprintf("%s/%s %s", publisher, id, version)
}

func advisoryIdentity(publisher, id string, number, revision int) string {
	return fmt.Sprintf("%s/%s number %d revision %d", publisher, id, number, revision)
}

func publisherIdentityOf(data []byte) (string, error) {
	p, err := ParsePublisher(data)
	if err != nil {
		return "", err
	}
	if err := checkHead(p.APIVersion, p.Kind, "Publisher"); err != nil {
		return "", err
	}
	return publisherIdentity(p.Publisher), nil
}

func manifestIdentity(data []byte) (string, error) {
	m, err := ParseReleaseManifest(data)
	if err != nil {
		return "", err
	}
	if err := checkHead(m.APIVersion, m.Kind, "ReleaseManifest"); err != nil {
		return "", err
	}
	return releaseIdentity(m.Publisher, m.ID, m.Version), nil
}

func advisoryIdentityOf(data []byte) (string, error) {
	a, err := ParseAdvisory(data)
	if err != nil {
		return "", err
	}
	if err := checkHead(a.APIVersion, a.Kind, "Advisory"); err != nil {
		return "", err
	}
	return advisoryIdentity(a.Publisher, a.ID, a.Number, a.Revision), nil
}

// checkHead requires a record of kind in the catalog apiVersion.
func checkHead(gotAPIVersion, gotKind, kind string) error {
	if gotAPIVersion != apiVersion || gotKind != kind {
		return fmt.Errorf("the file is a %s %s, not a %s %s", gotAPIVersion, gotKind, apiVersion, kind)
	}
	return nil
}

// checkIdentity checks that a publisher, a release or an advisory is at its
// canonical path and holds the record its index entry names, and keeps the
// support level of a publisher record that does.
func (v *verifier) checkIdentity(f listedFile, data []byte) {
	if f.Path != f.canonical {
		v.p.add(f.Path, "%s belongs at %s", f.want, f.canonical)
		return
	}
	got, err := f.identity(data)
	if err != nil {
		v.p.add(f.Path, "%v", err)
		return
	}
	if got != f.want {
		v.p.add(f.Path, "the file is %s, the index lists %s", got, f.want)
		return
	}
	if path.Dir(f.canonical) != publishersDir {
		return
	}
	if record, err := ParsePublisher(data); err == nil {
		v.support[record.Publisher] = record.Support
	}
}

// read returns the content of rel when its sha256 is want, else nil after
// adding the reason.
func (v *verifier) read(rel, want string) []byte {
	v.listed[rel] = true
	data, err := readRegular(v.root, rel)
	if err != nil {
		v.p.add(rel, "%v", err)
		return nil
	}
	if got := sha256Hex(data); got != want {
		v.p.add(rel, "sha256 is %s, the index lists %s", got, want)
		return nil
	}
	return data
}

func (v *verifier) checkSigned(rel string, data []byte, keys []signingKey) {
	if err := checkSigned(v.root, rel, data, keys); err != nil {
		v.p.add(rel, "%v", err)
	}
}

// unlisted reports files under products/, keys/ and publishers/ that are
// neither listed nor the bundle of a listed file. keys/keys.yaml is allowed:
// the signed index carries its content.
func (v *verifier) unlisted() {
	for _, dir := range []string{productsDir, keysDir, publishersDir} {
		refuseUnlisted(v.root, &v.p, dir, v.listed, IndexFile)
	}
}

// refuseUnlisted adds a problem for every file under dir that is not a regular
// file, or is neither keys/keys.yaml, a file in listed, nor the bundle of one.
func refuseUnlisted(root *os.Root, p *problems, dir string, listed map[string]bool, listing string) {
	err := fs.WalkDir(root.FS(), dir, func(rel string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && rel == dir {
			return fs.SkipDir
		}
		if err != nil || d.IsDir() {
			return err
		}
		switch {
		case !d.Type().IsRegular():
			p.add(rel, "not a regular file")
		case rel == keyListFile || listed[rel] || listed[strings.TrimSuffix(rel, BundleSuffix)] && strings.HasSuffix(rel, BundleSuffix):
		default:
			p.add(rel, "not listed in %s", listing)
		}
		return nil
	})
	if err != nil {
		p.add(dir, "%v", err)
	}
}
