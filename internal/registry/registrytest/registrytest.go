// Package registrytest runs an in-process OCI registry with referrers support
// and pushes signed fixture artifacts into it.
package registrytest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

const (
	helmConfigMediaType = "application/vnd.cncf.helm.config.v1+json"
	helmChartMediaType  = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
	bundleMediaType     = "application/vnd.dev.sigstore.bundle.v0.3+json"
	dssePayloadType     = "application/vnd.in-toto+json"
)

// Registry is a running in-process registry.
type Registry struct {
	Host string
}

// New starts a registry that stops when the test ends. Each wrap, in order,
// wraps the registry's handler, so that a test can change its responses.
func New(t *testing.T, wrap ...func(http.Handler) http.Handler) *Registry {
	t.Helper()
	h := registry.New(registry.WithReferrersSupport(true), registry.Logger(log.New(io.Discard, "", 0)))
	for _, w := range wrap {
		h = w(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Registry{Host: strings.TrimPrefix(srv.URL, "http://")}
}

// NewKey returns a P-256 key and the PEM of its public half.
func NewKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

// PushIndex pushes a multi-arch image index for linux/<arch> of every arch,
// plus an unknown/unknown attestation manifest, and returns its digest.
func (r *Registry) PushIndex(t *testing.T, ref string, archs ...string) v1.Hash {
	t.Helper()
	idx := mutate.IndexMediaType(empty.Index, types.OCIImageIndex)
	platforms := []v1.Platform{{OS: "unknown", Architecture: "unknown"}}
	for _, arch := range archs {
		platforms = append(platforms, v1.Platform{OS: "linux", Architecture: arch})
	}
	for _, p := range platforms {
		img, err := random.Image(64, 1)
		if err != nil {
			t.Fatal(err)
		}
		if img, err = mutate.ConfigFile(img, &v1.ConfigFile{OS: p.OS, Architecture: p.Architecture}); err != nil {
			t.Fatal(err)
		}
		idx = mutate.AppendManifests(idx, mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Platform: &p}})
	}
	if err := remote.WriteIndex(r.ref(t, ref), idx); err != nil {
		t.Fatal(err)
	}
	digest, err := idx.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

// PushImage pushes a linux/amd64 image and returns its digest.
func (r *Registry) PushImage(t *testing.T, ref string) v1.Hash {
	t.Helper()
	return r.PushImageFor(t, ref, "linux", "amd64")
}

// PushImageFor pushes a single-platform image whose configuration names os
// and arch, and returns its digest.
func (r *Registry) PushImageFor(t *testing.T, ref, os, arch string) v1.Hash {
	t.Helper()
	return r.PushImageForVariant(t, ref, os, arch, "")
}

// PushImageForVariant pushes a single-platform image whose configuration
// names os, arch and variant, and returns its digest.
func (r *Registry) PushImageForVariant(t *testing.T, ref, os, arch, variant string) v1.Hash {
	t.Helper()
	img, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	img, err = mutate.ConfigFile(img, &v1.ConfigFile{OS: os, Architecture: arch, Variant: variant})
	if err != nil {
		t.Fatal(err)
	}
	return r.write(t, ref, img)
}

// PushChart pushes an artifact shaped like a Helm chart whose configuration
// records the version ref's tag names, and returns its digest.
func (r *Registry) PushChart(t *testing.T, ref string) v1.Hash {
	t.Helper()
	parsed := r.ref(t, ref)
	config, err := json.Marshal(map[string]string{
		"apiVersion": "v2",
		"name":       path.Base(parsed.Context().RepositoryStr()),
		"version":    strings.ReplaceAll(parsed.Identifier(), "_", "+"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return r.PushChartConfig(t, ref, config)
}

// PushChartConfig pushes an artifact shaped like a Helm chart with config as
// its configuration, and returns its digest.
func (r *Registry) PushChartConfig(t *testing.T, ref string, config []byte) v1.Hash {
	t.Helper()
	target := r.ref(t, ref)
	content := make([]byte, 64)
	if _, err := rand.Read(content); err != nil {
		t.Fatal(err)
	}
	cfg := static.NewLayer(config, helmConfigMediaType)
	layer := static.NewLayer(content, helmChartMediaType)
	for _, l := range []v1.Layer{cfg, layer} {
		if err := remote.WriteLayer(target.Context(), l); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(v1.Manifest{
		SchemaVersion: 2,
		MediaType:     types.OCIManifestSchema1,
		Config:        descriptor(t, cfg),
		Layers:        []v1.Descriptor{descriptor(t, layer)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Put(target, rawManifest{raw, types.OCIManifestSchema1}); err != nil {
		t.Fatal(err)
	}
	digest, _, err := v1.SHA256(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

// PushRawIndex pushes an OCI image index of manifests, which need not exist,
// and returns its digest.
func (r *Registry) PushRawIndex(t *testing.T, ref string, manifests ...v1.Descriptor) v1.Hash {
	t.Helper()
	raw, err := json.Marshal(v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: manifests})
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Put(r.ref(t, ref), rawManifest{raw, types.OCIImageIndex}); err != nil {
		t.Fatal(err)
	}
	digest, _, err := v1.SHA256(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func (r *Registry) write(t *testing.T, ref string, img v1.Image) v1.Hash {
	t.Helper()
	if err := remote.Write(r.ref(t, ref), img); err != nil {
		t.Fatal(err)
	}
	digest, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

// Sign attaches a cosign signature by key over digest in repo as an OCI 1.1
// referrer, in the layout cosign v3 writes.
func (r *Registry) Sign(t *testing.T, repo string, digest v1.Hash, key *ecdsa.PrivateKey) {
	t.Helper()
	r.Attach(t, repo, digest, Bundle(t, key, digest.Hex))
}

// Attach pushes bundles as the layers of one signature referrer of digest in
// repo and returns the digest of the referrer manifest.
func (r *Registry) Attach(t *testing.T, repo string, digest v1.Hash, bundles ...[]byte) v1.Hash {
	t.Helper()
	repository, err := name.NewRepository(r.Host + "/" + repo)
	if err != nil {
		t.Fatal(err)
	}
	cfg := static.NewLayer([]byte("{}"), types.MediaType("application/vnd.oci.empty.v1+json"))
	if err := remote.WriteLayer(repository, cfg); err != nil {
		t.Fatal(err)
	}
	var layers []v1.Descriptor
	for _, b := range bundles {
		layer := static.NewLayer(b, types.MediaType(bundleMediaType))
		if err := remote.WriteLayer(repository, layer); err != nil {
			t.Fatal(err)
		}
		layers = append(layers, descriptor(t, layer))
	}
	manifest := v1.Manifest{
		SchemaVersion: 2,
		MediaType:     types.OCIManifestSchema1,
		ArtifactType:  bundleMediaType,
		Config:        descriptor(t, cfg),
		Layers:        layers,
		Subject:       &v1.Descriptor{MediaType: types.OCIImageIndex, Digest: digest},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	ref := repository.Digest("sha256:" + hex.EncodeToString(sum[:]))
	if err := remote.Put(ref, rawManifest{raw, types.OCIManifestSchema1}); err != nil {
		t.Fatal(err)
	}
	return v1.Hash{Algorithm: "sha256", Hex: hex.EncodeToString(sum[:])}
}

// Bundle returns a Sigstore bundle with a DSSE envelope signed by key over an
// in-toto statement whose subject has the sha256 hex digest.
func Bundle(t *testing.T, key *ecdsa.PrivateKey, digestHex string) []byte {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"_type":         "https://in-toto.io/Statement/v1",
		"predicateType": "https://sigstore.dev/cosign/sign/v1",
		"subject":       []any{map[string]any{"name": "fixture", "digest": map[string]string{"sha256": digestHex}}},
		"predicate":     map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pae(dssePayloadType, payload))
	sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := json.Marshal(map[string]any{
		"mediaType": bundleMediaType,
		"verificationMaterial": map[string]any{
			"publicKey": map[string]string{"hint": "fixture"},
		},
		"dsseEnvelope": map[string]any{
			"payload":     base64.StdEncoding.EncodeToString(payload),
			"payloadType": dssePayloadType,
			"signatures":  []any{map[string]string{"sig": base64.StdEncoding.EncodeToString(sig)}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return bundle
}

func (r *Registry) ref(t *testing.T, ref string) name.Reference {
	t.Helper()
	parsed, err := name.ParseReference(r.Host + "/" + ref)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func descriptor(t *testing.T, l v1.Layer) v1.Descriptor {
	t.Helper()
	digest, err := l.Digest()
	if err != nil {
		t.Fatal(err)
	}
	size, err := l.Size()
	if err != nil {
		t.Fatal(err)
	}
	mt, err := l.MediaType()
	if err != nil {
		t.Fatal(err)
	}
	return v1.Descriptor{MediaType: mt, Digest: digest, Size: size}
}

type rawManifest struct {
	raw       []byte
	mediaType types.MediaType
}

func (m rawManifest) RawManifest() ([]byte, error) { return m.raw, nil }

func (m rawManifest) MediaType() (types.MediaType, error) { return m.mediaType, nil }

func pae(payloadType string, payload []byte) []byte {
	return fmt.Appendf(nil, "DSSEv1 %d %s %d %s", len(payloadType), payloadType, len(payload), payload)
}

// File is one file of an artifact pushed with PushFiles. A Size other than
// zero is declared in the manifest instead of the length of Data.
type File struct {
	Title string
	Data  []byte
	Size  int64
}

// PushFiles pushes files as an artifact tagged ref, one layer per file with
// the org.opencontainers.image.title annotation, as oras push stores files.
func (r *Registry) PushFiles(t *testing.T, ref string, files ...File) {
	t.Helper()
	target := r.ref(t, ref)
	cfg := static.NewLayer([]byte("{}"), types.MediaType("application/vnd.oci.empty.v1+json"))
	if err := remote.WriteLayer(target.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	manifest := v1.Manifest{SchemaVersion: 2, MediaType: types.OCIManifestSchema1, ArtifactType: "application/vnd.example.catalog.v1", Config: descriptor(t, cfg)}
	for _, f := range files {
		layer := static.NewLayer(f.Data, types.MediaType("application/vnd.oci.image.layer.v1.tar"))
		if err := remote.WriteLayer(target.Context(), layer); err != nil {
			t.Fatal(err)
		}
		d := descriptor(t, layer)
		d.Annotations = map[string]string{"org.opencontainers.image.title": f.Title}
		if f.Size != 0 {
			d.Size = f.Size
		}
		manifest.Layers = append(manifest.Layers, d)
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Put(target, rawManifest{raw, types.OCIManifestSchema1}); err != nil {
		t.Fatal(err)
	}
}
