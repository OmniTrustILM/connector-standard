// Package registry resolves OCI artifacts and verifies their cosign signatures,
// stored as OCI 1.1 referrers holding a Sigstore bundle with a DSSE envelope.
package registry

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	_ "crypto/sha512" // registers SHA-384 and SHA-512 for P-384 and P-521 signatures
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
)

// DefaultKey is the organisation's cosign public key.
//
//go:embed omnitrust-cosign.pub
var DefaultKey []byte

const (
	bundleMediaType = "application/vnd.dev.sigstore.bundle.v0.3+json"
	dssePayloadType = "application/vnd.in-toto+json"
	statementType   = "https://in-toto.io/Statement/v1"
	cosignPredicate = "https://sigstore.dev/cosign/sign/v1"

	chartConfigMediaType = "application/vnd.cncf.helm.config.v1+json"
	chartLayerMediaType  = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"

	maxBundleSize = 1 << 20
	maxBundles    = 8
	maxConfigSize = 1 << 20
	maxReferrers  = 100
)

var (
	imageMediaTypes    = []types.MediaType{types.OCIImageIndex, types.DockerManifestList, types.OCIManifestSchema1, types.DockerManifestSchema2}
	manifestMediaTypes = []types.MediaType{types.OCIManifestSchema1, types.DockerManifestSchema2}
	// signatureArtifactTypes are the artifact types a registry may report for a
	// signature referrer: the bundle type, or, from a registry that ignores the
	// manifest's artifactType, its empty config type or none.
	signatureArtifactTypes = []string{bundleMediaType, "application/vnd.oci.empty.v1+json", ""}
)

// Key is a public key that may sign artifacts.
type Key struct {
	ID  string // sha256: and the hex sha256 of the key's PKIX DER
	pub *ecdsa.PublicKey
}

// ParseKey reads a PEM ECDSA public key.
func ParseKey(pemData []byte) (Key, error) {
	pub, err := catalog.ParsePublicKey(pemData)
	if err != nil {
		return Key{}, err
	}
	id, err := catalog.KeyFingerprint(pub)
	if err != nil {
		return Key{}, err
	}
	return Key{ID: id, pub: pub}, nil
}

// Client reads a registry with the credentials of the Docker configuration.
type Client struct {
	keys []Key
	opts []remote.Option
}

// New returns a client that accepts signatures by any of keys. Extra options
// come after the defaults.
func New(keys []Key, opts ...remote.Option) *Client {
	return &Client{keys: keys, opts: append([]remote.Option{remote.WithAuthFromKeychain(authn.DefaultKeychain)}, opts...)}
}

// Image is a resolved, signed image.
type Image struct {
	Digest    string
	Platforms []catalog.Platform // unknown/unknown attestation manifests are left out
	KeyID     string
}

// Artifact is a resolved, signed Helm chart.
type Artifact struct {
	Digest  string
	KeyID   string
	Version string // the version in the chart's configuration
}

func (c *Client) options(ctx context.Context) []remote.Option {
	return append([]remote.Option{remote.WithContext(ctx)}, c.opts...)
}

// get fetches the manifest ref names, refusing one whose bytes do not hash to
// its digest, whose media type differs from its Content-Type or is not one of
// accepted.
func (c *Client) get(ctx context.Context, ref name.Reference, accepted ...types.MediaType) (*remote.Descriptor, error) {
	desc, err := remote.Get(ref, c.options(ctx)...)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(desc.Manifest)
	if desc.Digest != (v1.Hash{Algorithm: "sha256", Hex: hex.EncodeToString(sum[:])}) {
		return nil, fmt.Errorf("the manifest does not match its digest %s", desc.Digest)
	}
	if err := checkServedMediaType(desc.Manifest, desc.MediaType); err != nil {
		return nil, fmt.Errorf("manifest %s: %w", desc.Digest, err)
	}
	if !slices.Contains(accepted, desc.MediaType) {
		return nil, fmt.Errorf("manifest %s has media type %q", desc.Digest, desc.MediaType)
	}
	return desc, nil
}

// Image resolves ref, an image with a tag or digest, and verifies its signature over the
// digest ref resolves to before it reads the platforms.
func (c *Client) Image(ctx context.Context, ref string) (*Image, error) {
	r, err := name.ParseReference(ref)
	if err != nil {
		return nil, fmt.Errorf("image %s: %w", ref, err)
	}
	desc, err := c.get(ctx, r, imageMediaTypes...)
	if err != nil {
		return nil, fmt.Errorf("image %s: %w", ref, err)
	}
	keyID, err := c.verify(ctx, r.Context().Digest(desc.Digest.String()))
	if err != nil {
		return nil, fmt.Errorf("image %s: %w", ref, err)
	}
	platforms, err := c.platforms(ctx, r.Context(), desc)
	if err != nil {
		return nil, fmt.Errorf("image %s: %w", ref, err)
	}
	return &Image{Digest: desc.Digest.String(), Platforms: platforms, KeyID: keyID}, nil
}

// platforms returns the platforms of an image or an image index. Each child of
// an index is fetched, and its configuration must name the platform the index
// gives it.
func (c *Client) platforms(ctx context.Context, repo name.Repository, desc *remote.Descriptor) ([]catalog.Platform, error) {
	if !desc.MediaType.IsIndex() {
		cfg, err := c.config(ctx, repo, desc.Manifest)
		if err != nil {
			return nil, err
		}
		if !runnable(cfg.OS, cfg.Architecture) {
			return nil, fmt.Errorf("the image is for %q/%q, not a runnable platform", cfg.OS, cfg.Architecture)
		}
		return []catalog.Platform{{OS: cfg.OS, Arch: cfg.Architecture, Variant: cfg.Variant, Digest: desc.Digest.String()}}, nil
	}
	idx, err := v1.ParseIndexManifest(bytes.NewReader(desc.Manifest))
	if err != nil {
		return nil, err
	}
	var out []catalog.Platform
	for _, m := range idx.Manifests {
		if m.Platform == nil || !runnable(m.Platform.OS, m.Platform.Architecture) {
			continue
		}
		p := catalog.Platform{OS: m.Platform.OS, Arch: m.Platform.Architecture, Variant: m.Platform.Variant, Digest: m.Digest.String()}
		if slices.ContainsFunc(out, func(q catalog.Platform) bool { return q.Name() == p.Name() }) {
			return nil, fmt.Errorf("the index has more than one %s manifest", p.Name())
		}
		if err := c.checkPlatform(ctx, repo, p); err != nil {
			return nil, fmt.Errorf("%s manifest %s: %w", p.Name(), p.Digest, err)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("the index has no runnable platform manifest")
	}
	return out, nil
}

// runnable reports whether os and arch name a platform an image can run on,
// not the unknown/unknown of an attestation or an empty field.
func runnable(os, arch string) bool {
	return os != "" && arch != "" && os != "unknown" && arch != "unknown"
}

func (c *Client) checkPlatform(ctx context.Context, repo name.Repository, p catalog.Platform) error {
	child, err := c.get(ctx, repo.Digest(p.Digest), manifestMediaTypes...)
	if err != nil {
		return err
	}
	cfg, err := c.config(ctx, repo, child.Manifest)
	if err != nil {
		return err
	}
	if cfg.OS != p.OS || cfg.Architecture != p.Arch || cfg.Variant != "" && p.Variant != "" && cfg.Variant != p.Variant {
		return fmt.Errorf("the image is for %s", catalog.Platform{OS: cfg.OS, Arch: cfg.Architecture, Variant: cfg.Variant}.Name())
	}
	return nil
}

// config reads the configuration of the image manifest raw.
func (c *Client) config(ctx context.Context, repo name.Repository, raw []byte) (*v1.ConfigFile, error) {
	m, err := v1.ParseManifest(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	data, err := c.readConfig(ctx, repo, m.Config.Digest)
	if err != nil {
		return nil, err
	}
	return v1.ParseConfigFile(bytes.NewReader(data))
}

// readConfig reads the configuration blob digest in repo.
func (c *Client) readConfig(ctx context.Context, repo name.Repository, digest v1.Hash) ([]byte, error) {
	layer, err := remote.Layer(repo.Digest(digest.String()), c.options(ctx)...)
	if err != nil {
		return nil, err
	}
	return readLimited(layer, maxConfigSize)
}

// Artifact resolves ref, a Helm chart with a tag or digest, and verifies its signature.
func (c *Client) Artifact(ctx context.Context, ref string) (*Artifact, error) {
	r, err := name.ParseReference(ref)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref, err)
	}
	desc, err := c.get(ctx, r, types.OCIManifestSchema1)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref, err)
	}
	m, err := v1.ParseManifest(bytes.NewReader(desc.Manifest))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref, err)
	}
	if m.Config.MediaType != chartConfigMediaType || !slices.ContainsFunc(m.Layers, func(l v1.Descriptor) bool { return l.MediaType == chartLayerMediaType }) {
		return nil, fmt.Errorf("%s is not a Helm chart", ref)
	}
	keyID, err := c.verify(ctx, r.Context().Digest(desc.Digest.String()))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref, err)
	}
	version, err := c.chartVersion(ctx, r.Context(), m.Config.Digest)
	if err != nil {
		return nil, fmt.Errorf("%s: chart config: %w", ref, err)
	}
	return &Artifact{Digest: desc.Digest.String(), KeyID: keyID, Version: version}, nil
}

// chartVersion reads the version from the chart configuration blob config.
func (c *Client) chartVersion(ctx context.Context, repo name.Repository, config v1.Hash) (string, error) {
	data, err := c.readConfig(ctx, repo, config)
	if err != nil {
		return "", err
	}
	var chart struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &chart); err != nil {
		return "", err
	}
	return chart.Version, nil
}

// verify returns the id of a key that signed d.
func (c *Client) verify(ctx context.Context, d name.Digest) (string, error) {
	idx, err := remote.Referrers(d, c.options(ctx)...)
	if err != nil {
		return "", fmt.Errorf("list signatures of %s: %w", d.DigestStr(), err)
	}
	manifest, err := idx.IndexManifest()
	if err != nil {
		return "", err
	}
	found, tried := 0, 0
	var problems []error
	for _, m := range manifest.Manifests {
		if !slices.Contains(signatureArtifactTypes, m.ArtifactType) {
			continue
		}
		if tried == maxReferrers {
			break
		}
		tried++
		bundles, err := c.bundles(ctx, d, m.Digest)
		if err != nil {
			problems = append(problems, fmt.Errorf("read signature %s: %w", m.Digest, err))
			continue
		}
		found += len(bundles)
		if id, ok := c.signer(bundles, d.DigestStr()); ok {
			return id, nil
		}
	}
	if found == 0 && len(problems) == 0 {
		return "", fmt.Errorf("%s is not signed", d.DigestStr())
	}
	return "", errors.Join(append([]error{fmt.Errorf("no signature of %s verifies with the given keys", d.DigestStr())}, problems...)...)
}

// signer returns the id of a key that verifies one of bundles for digest.
func (c *Client) signer(bundles [][]byte, digest string) (string, bool) {
	for _, b := range bundles {
		for _, k := range c.keys {
			if verifyBundle(k.pub, b, digest) == nil {
				return k.ID, true
			}
		}
	}
	return "", false
}

// bundles returns the Sigstore bundle layers of the referrer manifest digest
// of subject: at most maxBundles layers and maxBundleSize bytes in all.
func (c *Client) bundles(ctx context.Context, subject name.Digest, digest v1.Hash) ([][]byte, error) {
	ref := subject.Context().Digest(digest.String())
	desc, err := c.get(ctx, ref, types.OCIManifestSchema1)
	if err != nil {
		return nil, err
	}
	manifest, err := v1.ParseManifest(bytes.NewReader(desc.Manifest))
	if err != nil {
		return nil, err
	}
	if manifest.Subject == nil || manifest.Subject.Digest.String() != subject.DigestStr() {
		return nil, fmt.Errorf("the signature is not attached to %s", subject.DigestStr())
	}
	layers := slices.DeleteFunc(manifest.Layers, func(l v1.Descriptor) bool { return l.MediaType != bundleMediaType })
	if len(layers) > maxBundles {
		return nil, fmt.Errorf("the signature referrer has %d bundle layers, more than %d", len(layers), maxBundles)
	}
	var out [][]byte
	budget := int64(maxBundleSize)
	for _, l := range layers {
		layer, err := remote.Layer(ref.Context().Digest(l.Digest.String()), c.options(ctx)...)
		if err != nil {
			return nil, err
		}
		raw, err := readLimited(layer, budget)
		if err != nil {
			return nil, err
		}
		budget -= int64(len(raw))
		out = append(out, raw)
	}
	return out, nil
}

// readLimited reads the blob of layer, refusing one larger than limit bytes.
func readLimited(layer v1.Layer, limit int64) ([]byte, error) {
	rc, err := layer.Compressed()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("blob too large: more than %d bytes", limit)
	}
	return raw, nil
}

type sigstoreBundle struct {
	MediaType        string          `json:"mediaType"`
	MessageSignature json.RawMessage `json:"messageSignature"`
	DSSEEnvelope     *struct {
		Payload     string `json:"payload"`
		PayloadType string `json:"payloadType"`
		Signatures  []struct {
			Sig string `json:"sig"`
		} `json:"signatures"`
	} `json:"dsseEnvelope"`
}

type statement struct {
	Type          string `json:"_type"`
	PredicateType string `json:"predicateType"`
	Subject       []struct {
		Digest map[string]string `json:"digest"`
	} `json:"subject"`
}

// verifyBundle checks that raw is a DSSE bundle signed by key whose in-toto
// statement names digest as its subject.
func verifyBundle(key *ecdsa.PublicKey, raw []byte, digest string) error {
	var b sigstoreBundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return err
	}
	if b.DSSEEnvelope == nil || b.MessageSignature != nil {
		return errors.New("the bundle does not hold exactly a DSSE envelope")
	}
	env := b.DSSEEnvelope
	if len(env.Signatures) != 1 {
		return fmt.Errorf("the envelope has %d signatures, not one", len(env.Signatures))
	}
	if b.MediaType != bundleMediaType || env.PayloadType != dssePayloadType {
		return fmt.Errorf("bundle %q with payload %q", b.MediaType, env.PayloadType)
	}
	payload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return err
	}
	hash := hashFor(key.Curve)
	h := hash.New()
	h.Write(pae(env.PayloadType, payload))
	sum := h.Sum(nil)
	sig, err := base64.StdEncoding.DecodeString(env.Signatures[0].Sig)
	if err != nil || !ecdsa.VerifyASN1(key, sum, sig) {
		return errors.New("the signature does not verify with the key")
	}
	var st statement
	if err := json.Unmarshal(payload, &st); err != nil {
		return err
	}
	if st.Type != statementType || st.PredicateType != cosignPredicate {
		return fmt.Errorf("statement %q with predicate %q", st.Type, st.PredicateType)
	}
	want, err := v1.NewHash(digest)
	if err != nil {
		return err
	}
	for _, s := range st.Subject {
		if s.Digest[want.Algorithm] == want.Hex {
			return nil
		}
	}
	return fmt.Errorf("the statement does not name %s", digest)
}

// hashFor is the hash cosign uses with an ECDSA key on curve.
func hashFor(curve elliptic.Curve) crypto.Hash {
	switch curve.Params().BitSize {
	case 384:
		return crypto.SHA384
	case 521:
		return crypto.SHA512
	}
	return crypto.SHA256
}

// pae is the DSSE pre-authentication encoding of a payload.
func pae(payloadType string, payload []byte) []byte {
	return fmt.Appendf(nil, "DSSEv1 %d %s %d %s", len(payloadType), payloadType, len(payload), payload)
}

// checkServedMediaType refuses a manifest whose own mediaType differs from the
// media type it was served as; a manifest that names none is left to its type.
func checkServedMediaType(manifest []byte, served types.MediaType) error {
	var body struct {
		MediaType types.MediaType `json:"mediaType"`
	}
	if err := json.Unmarshal(manifest, &body); err != nil {
		return err
	}
	if body.MediaType != "" && body.MediaType != served {
		return fmt.Errorf("has media type %q, served as %q", body.MediaType, served)
	}
	return nil
}
