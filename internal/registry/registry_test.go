package registry

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/registry/registrytest"
)

func parseKey(t *testing.T, pemData []byte) Key {
	t.Helper()
	k, err := ParseKey(pemData)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestDefaultKeyParses(t *testing.T) {
	k := parseKey(t, DefaultKey)
	if !strings.HasPrefix(k.ID, "sha256:") || len(k.ID) != 71 {
		t.Errorf("key id %q", k.ID)
	}
	if _, err := ParseKey([]byte("not a key")); err == nil {
		t.Error("a broken key parsed")
	}
}

func TestImage(t *testing.T) {
	ctx := context.Background()
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	_, otherPub := registrytest.NewKey(t)
	key := parseKey(t, pub)

	digest := reg.PushIndex(t, "example/app:1.0.0", "amd64", "arm64")
	reg.Sign(t, "example/app", digest, priv)

	c := New([]Key{parseKey(t, otherPub), key})
	img, err := c.Image(ctx, reg.Host+"/example/app:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if img.Digest != digest.String() || img.KeyID != key.ID {
		t.Errorf("got %+v, want digest %s and key %s", img, digest, key.ID)
	}
	if len(img.Platforms) != 2 || img.Platforms[0].Arch != "amd64" || img.Platforms[1].Arch != "arm64" {
		t.Errorf("platforms %+v", img.Platforms)
	}

	single := reg.PushImage(t, "example/single:1.0.0")
	reg.Sign(t, "example/single", single, priv)
	img, err = c.Image(ctx, reg.Host+"/example/single:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(img.Platforms) != 1 || img.Platforms[0].OS != "linux" || img.Platforms[0].Arch != "amd64" || img.Platforms[0].Digest != single.String() {
		t.Errorf("platforms %+v", img.Platforms)
	}
}

func TestImageErrorsNameTheReference(t *testing.T) {
	ctx := context.Background()
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	_, otherPub := registrytest.NewKey(t)
	signed := reg.PushIndex(t, "example/app:1.0.0", "amd64")
	reg.Sign(t, "example/app", signed, priv)
	reg.PushIndex(t, "example/unsigned:1.0.0", "amd64")

	for _, tc := range []struct {
		name, ref, want string
		key             []byte
	}{
		{"missing", "example/app:9.9.9", "example/app:9.9.9", pub},
		{"unsigned", "example/unsigned:1.0.0", "is not signed", pub},
		{"wrong key", "example/app:1.0.0", "no signature of " + signed.String() + " verifies", otherPub},
		{"bad reference", "Example/App:x", "Example/App", pub},
	} {
		_, err := New([]Key{parseKey(t, tc.key)}).Image(ctx, reg.Host+"/"+tc.ref)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), tc.ref) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestArtifactRefusesAnUnreadableChartConfig(t *testing.T) {
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	digest := reg.PushChartConfig(t, "charts/example:1.0.0", []byte("not json"))
	reg.Sign(t, "charts/example", digest, priv)
	_, err := New([]Key{parseKey(t, pub)}).Artifact(context.Background(), reg.Host+"/charts/example:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "chart config") {
		t.Errorf("got %v", err)
	}
}

func TestArtifact(t *testing.T) {
	ctx := context.Background()
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	key := parseKey(t, pub)
	c := New([]Key{key})

	digest := reg.PushChart(t, "charts/example:1.0.0")
	reg.Sign(t, "charts/example", digest, priv)
	got, err := c.Artifact(ctx, reg.Host+"/charts/example:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.Digest != digest.String() || got.KeyID != key.ID || got.Version != "1.0.0" {
		t.Errorf("got %+v", got)
	}

	reg.PushChart(t, "charts/unsigned:1.0.0")
	for _, ref := range []string{"charts/unsigned:1.0.0", "charts/missing:1.0.0", "Bad:ref"} {
		if _, err := c.Artifact(ctx, reg.Host+"/"+ref); err == nil || !strings.Contains(err.Error(), ref) {
			t.Errorf("%s: %v", ref, err)
		}
	}
}

func TestSignatureForAnotherDigestIsRefused(t *testing.T) {
	ctx := context.Background()
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	digest := reg.PushChart(t, "charts/example:1.0.0")
	other := reg.PushChart(t, "charts/example:2.0.0")
	reg.Attach(t, "charts/example", digest, registrytest.Bundle(t, priv, other.Hex))

	_, err := New([]Key{parseKey(t, pub)}).Artifact(ctx, reg.Host+"/charts/example:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "verifies") {
		t.Errorf("got %v", err)
	}
}

func TestOversizedBundleIsAnError(t *testing.T) {
	ctx := context.Background()
	reg := registrytest.New(t)
	_, pub := registrytest.NewKey(t)
	digest := reg.PushChart(t, "charts/example:1.0.0")
	reg.Attach(t, "charts/example", digest, make([]byte, maxBundleSize+1))

	_, err := New([]Key{parseKey(t, pub)}).Artifact(ctx, reg.Host+"/charts/example:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("got %v", err)
	}
}

func TestReferrerWithTooManyBundlesIsAnError(t *testing.T) {
	ctx := context.Background()
	reg := registrytest.New(t)
	_, pub := registrytest.NewKey(t)
	digest := reg.PushChart(t, "charts/example:1.0.0")
	bundles := make([][]byte, maxBundles+1)
	for i := range bundles {
		bundles[i] = []byte{byte(i)}
	}
	reg.Attach(t, "charts/example", digest, bundles...)

	_, err := New([]Key{parseKey(t, pub)}).Artifact(ctx, reg.Host+"/charts/example:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "bundle layers") {
		t.Errorf("got %v", err)
	}
}

func TestBundlesOfOneReferrerShareTheSizeLimit(t *testing.T) {
	ctx := context.Background()
	reg := registrytest.New(t)
	_, pub := registrytest.NewKey(t)
	digest := reg.PushChart(t, "charts/example:1.0.0")
	half := maxBundleSize/2 + 1
	reg.Attach(t, "charts/example", digest, make([]byte, half), bytes.Repeat([]byte{1}, half))

	_, err := New([]Key{parseKey(t, pub)}).Artifact(ctx, reg.Host+"/charts/example:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("got %v", err)
	}
}

func TestVerifyBundle(t *testing.T) {
	priv, _ := registrytest.NewKey(t)
	digest := v1.Hash{Algorithm: "sha256", Hex: strings.Repeat("ab", 32)}
	good := registrytest.Bundle(t, priv, digest.Hex)
	if err := verifyBundle(&priv.PublicKey, good, digest.String()); err != nil {
		t.Fatal(err)
	}

	edit := func(change func(b map[string]any, env map[string]any)) []byte {
		var b map[string]any
		if err := json.Unmarshal(good, &b); err != nil {
			t.Fatal(err)
		}
		change(b, b["dsseEnvelope"].(map[string]any))
		out, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	resign := func(payload []byte) func(b, env map[string]any) {
		return func(_, env map[string]any) {
			sum := sha256Sum(pae(dssePayloadType, payload))
			sig, err := ecdsa.SignASN1(rand.Reader, priv, sum)
			if err != nil {
				t.Fatal(err)
			}
			env["payload"] = base64.StdEncoding.EncodeToString(payload)
			env["signatures"] = []any{map[string]string{"sig": base64.StdEncoding.EncodeToString(sig)}}
		}
	}
	for name, raw := range map[string][]byte{
		"not json":           []byte("{"),
		"wrong media type":   edit(func(b, _ map[string]any) { b["mediaType"] = "x" }),
		"payload not b64":    edit(func(_, env map[string]any) { env["payload"] = "%%%" }),
		"bad signature":      edit(func(_, env map[string]any) { env["signatures"] = []any{map[string]string{"sig": "AAAA"}} }),
		"statement not json": edit(resign([]byte("{"))),
		"wrong predicate":    edit(resign([]byte(`{"_type":"` + statementType + `","predicateType":"x"}`))),
	} {
		if err := verifyBundle(&priv.PublicKey, raw, digest.String()); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
	if err := verifyBundle(&priv.PublicKey, good, "not a digest"); err == nil {
		t.Error("a bad digest passed")
	}
}

func TestLargerCurves(t *testing.T) {
	for _, curve := range []elliptic.Curve{elliptic.P384(), elliptic.P521()} {
		priv, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		key := parseKey(t, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
		payload := []byte(`{"_type":"` + statementType + `","predicateType":"` + cosignPredicate + `","subject":[{"digest":{"sha256":"` + strings.Repeat("cd", 32) + `"}}]}`)
		h := hashFor(curve).New()
		h.Write(pae(dssePayloadType, payload))
		sig, err := ecdsa.SignASN1(rand.Reader, priv, h.Sum(nil))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]any{
			"mediaType": bundleMediaType,
			"dsseEnvelope": map[string]any{
				"payload": base64.StdEncoding.EncodeToString(payload), "payloadType": dssePayloadType,
				"signatures": []any{map[string]string{"sig": base64.StdEncoding.EncodeToString(sig)}},
			},
		})
		if err := verifyBundle(key.pub, raw, "sha256:"+strings.Repeat("cd", 32)); err != nil {
			t.Errorf("%s: %v", curve.Params().Name, err)
		}
	}
}

func sha256Sum(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

// serve answers requests for path with body, the media type and the digest
// header, and passes every other request on.
func serve(path *string, body *[]byte, mediaType types.MediaType, digest *v1.Hash) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if *path == "" || r.URL.Path != *path {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Content-Type", string(mediaType))
			w.Header().Set("Docker-Content-Digest", digest.String())
			w.Header().Set("Content-Length", strconv.Itoa(len(*body)))
			if r.Method != http.MethodHead {
				_, _ = w.Write(*body)
			}
		})
	}
}

func manifestOf(t *testing.T, reg *registrytest.Registry, ref string) []byte {
	t.Helper()
	resp, err := http.Get("http://" + reg.Host + "/v2/" + strings.Replace(ref, ":", "/manifests/", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestArtifactHashesTheManifest(t *testing.T) {
	var path string
	var body []byte
	var signed v1.Hash
	reg := registrytest.New(t, serve(&path, &body, types.DockerManifestSchema1Signed, &signed))
	priv, pub := registrytest.NewKey(t)
	signed = reg.PushChart(t, "charts/example:1.0.0")
	reg.Sign(t, "charts/example", signed, priv)
	reg.PushChart(t, "charts/example:2.0.0")
	body, path = manifestOf(t, reg, "charts/example:2.0.0"), "/v2/charts/example/manifests/2.0.0"

	_, err := New([]Key{parseKey(t, pub)}).Artifact(context.Background(), reg.Host+"/charts/example:2.0.0")
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("got %v", err)
	}
}

func TestArtifactMustBeAChart(t *testing.T) {
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	image := reg.PushImage(t, "charts/example:1.0.0")
	reg.Sign(t, "charts/example", image, priv)
	_, err := New([]Key{parseKey(t, pub)}).Artifact(context.Background(), reg.Host+"/charts/example:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "media type") && !strings.Contains(err.Error(), "Helm chart") {
		t.Errorf("got %v", err)
	}
}

func TestImageResolvesPlatformManifests(t *testing.T) {
	ctx := context.Background()
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	c := New([]Key{parseKey(t, pub)})
	amd64 := reg.PushImage(t, "example/app:amd64")
	linux := func(arch string, digest v1.Hash, mt types.MediaType) v1.Descriptor {
		return v1.Descriptor{MediaType: mt, Digest: digest, Size: 1, Platform: &v1.Platform{OS: "linux", Architecture: arch}}
	}
	missing := v1.Hash{Algorithm: "sha256", Hex: strings.Repeat("0", 64)}
	for name, tc := range map[string]struct {
		manifests []v1.Descriptor
		want      string
	}{
		"missing child":      {[]v1.Descriptor{linux("amd64", amd64, types.DockerManifestSchema2), linux("arm64", missing, "")}, "linux/arm64"},
		"other platform":     {[]v1.Descriptor{linux("arm64", amd64, types.DockerManifestSchema2)}, "is for linux/amd64"},
		"duplicate platform": {[]v1.Descriptor{linux("amd64", amd64, types.DockerManifestSchema2), linux("amd64", amd64, types.DockerManifestSchema2)}, "more than one linux/amd64"},
	} {
		t.Run(name, func(t *testing.T) {
			digest := reg.PushRawIndex(t, "example/app:"+strings.ReplaceAll(name, " ", "-"), tc.manifests...)
			reg.Sign(t, "example/app", digest, priv)
			_, err := c.Image(ctx, reg.Host+"/example/app:"+strings.ReplaceAll(name, " ", "-"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestImageResolvesArmVariants(t *testing.T) {
	ctx := context.Background()
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	c := New([]Key{parseKey(t, pub)})
	v6 := reg.PushImageForVariant(t, "example/app:v6", "linux", "arm", "v6")
	v7 := reg.PushImageForVariant(t, "example/app:v7", "linux", "arm", "v7")
	arm := func(variant string, digest v1.Hash) v1.Descriptor {
		return v1.Descriptor{MediaType: types.DockerManifestSchema2, Digest: digest, Size: 1, Platform: &v1.Platform{OS: "linux", Architecture: "arm", Variant: variant}}
	}

	digest := reg.PushRawIndex(t, "example/app:1.0.0", arm("v6", v6), arm("v7", v7))
	reg.Sign(t, "example/app", digest, priv)
	got, err := c.Image(ctx, reg.Host+"/example/app:1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	want := []catalog.Platform{{OS: "linux", Arch: "arm", Variant: "v6", Digest: v6.String()}, {OS: "linux", Arch: "arm", Variant: "v7", Digest: v7.String()}}
	if !slices.Equal(got.Platforms, want) {
		t.Errorf("got %v, want %v", got.Platforms, want)
	}

	digest = reg.PushRawIndex(t, "example/app:other-variant", arm("v7", v6))
	reg.Sign(t, "example/app", digest, priv)
	if _, err := c.Image(ctx, reg.Host+"/example/app:other-variant"); err == nil || !strings.Contains(err.Error(), "is for linux/arm/v6") {
		t.Errorf("got %v", err)
	}

	noVariant := reg.PushImageFor(t, "example/app:no-variant", "linux", "arm")
	digest = reg.PushRawIndex(t, "example/app:config-without-variant", arm("v7", noVariant))
	reg.Sign(t, "example/app", digest, priv)
	if _, err := c.Image(ctx, reg.Host+"/example/app:config-without-variant"); err != nil {
		t.Errorf("a configuration without a variant: %v", err)
	}

	digest = reg.PushRawIndex(t, "example/app:duplicate-variant", arm("v7", v7), arm("v7", v7))
	reg.Sign(t, "example/app", digest, priv)
	if _, err := c.Image(ctx, reg.Host+"/example/app:duplicate-variant"); err == nil || !strings.Contains(err.Error(), "more than one linux/arm/v7") {
		t.Errorf("got %v", err)
	}
}

func TestSignatureMustBeAttachedToTheDigest(t *testing.T) {
	var from, to string
	rewrite := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if from != "" && r.URL.Path == from {
				r.URL.Path = to
			}
			next.ServeHTTP(w, r)
		})
	}
	reg := registrytest.New(t, rewrite)
	priv, pub := registrytest.NewKey(t)
	digest := reg.PushChart(t, "charts/example:1.0.0")
	other := reg.PushChart(t, "charts/example:2.0.0")
	reg.Attach(t, "charts/example", other, registrytest.Bundle(t, priv, digest.Hex))
	from, to = "/v2/charts/example/referrers/"+digest.String(), "/v2/charts/example/referrers/"+other.String()

	_, err := New([]Key{parseKey(t, pub)}).Artifact(context.Background(), reg.Host+"/charts/example:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "not attached to "+digest.String()) {
		t.Errorf("got %v", err)
	}
}

func TestVerifyContinuesPastUnusableSignatures(t *testing.T) {
	var first v1.Hash
	firstReferrer := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.Contains(r.URL.Path, "/referrers/") {
				next.ServeHTTP(w, r)
				return
			}
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			var idx v1.IndexManifest
			if err := json.Unmarshal(rec.Body.Bytes(), &idx); err != nil {
				t.Error(err)
			}
			for i, m := range idx.Manifests {
				if m.Digest == first {
					idx.Manifests[0], idx.Manifests[i] = idx.Manifests[i], idx.Manifests[0]
				}
			}
			w.Header().Set("Content-Type", string(types.OCIImageIndex))
			_ = json.NewEncoder(w).Encode(idx)
		})
	}
	reg := registrytest.New(t, firstReferrer)
	priv, pub := registrytest.NewKey(t)
	digest := reg.PushChart(t, "charts/example:1.0.0")
	first = reg.Attach(t, "charts/example", digest, make([]byte, maxBundleSize+1))
	reg.Sign(t, "charts/example", digest, priv)

	if _, err := New([]Key{parseKey(t, pub)}).Artifact(context.Background(), reg.Host+"/charts/example:1.0.0"); err != nil {
		t.Error(err)
	}
}

func TestVerifyBundleRefusesAmbiguousBundles(t *testing.T) {
	priv, _ := registrytest.NewKey(t)
	digest := "sha256:" + strings.Repeat("ab", 32)
	edit := func(change func(b, env map[string]any)) []byte {
		var b map[string]any
		if err := json.Unmarshal(registrytest.Bundle(t, priv, strings.Repeat("ab", 32)), &b); err != nil {
			t.Fatal(err)
		}
		change(b, b["dsseEnvelope"].(map[string]any))
		out, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for name, raw := range map[string][]byte{
		"two signatures": edit(func(_, env map[string]any) {
			sigs := env["signatures"].([]any)
			env["signatures"] = append(sigs, map[string]string{"sig": "AAAA"})
		}),
		"both content variants": edit(func(b, _ map[string]any) {
			b["messageSignature"] = map[string]any{"signature": "AAAA"}
		}),
		"no envelope": edit(func(b, _ map[string]any) { delete(b, "dsseEnvelope") }),
	} {
		if err := verifyBundle(&priv.PublicKey, raw, digest); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
}

func TestContentTypeMustMatchTheManifestMediaType(t *testing.T) {
	var path string
	var body []byte
	var digest v1.Hash
	reg := registrytest.New(t, serve(&path, &body, types.OCIImageIndex, &digest))
	priv, pub := registrytest.NewKey(t)
	digest = reg.PushImage(t, "example/app:1.0.0")
	reg.Sign(t, "example/app", digest, priv)
	body, path = manifestOf(t, reg, "example/app:1.0.0"), "/v2/example/app/manifests/1.0.0"

	_, err := New([]Key{parseKey(t, pub)}).Image(context.Background(), reg.Host+"/example/app:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "media type") {
		t.Errorf("got %v", err)
	}
}

func TestReferrersOfOtherTypesDoNotCountTowardsTheLimit(t *testing.T) {
	others := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.Contains(r.URL.Path, "/referrers/") {
				next.ServeHTTP(w, r)
				return
			}
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			var idx v1.IndexManifest
			if err := json.Unmarshal(rec.Body.Bytes(), &idx); err != nil {
				t.Error(err)
			}
			var junk []v1.Descriptor
			for i := range maxReferrers {
				sum := sha256.Sum256([]byte(strconv.Itoa(i)))
				junk = append(junk, v1.Descriptor{
					MediaType:    types.OCIManifestSchema1,
					ArtifactType: "application/vnd.example.sbom.v1+json",
					Digest:       v1.Hash{Algorithm: "sha256", Hex: hex.EncodeToString(sum[:])},
					Size:         1,
				})
			}
			idx.Manifests = append(junk, idx.Manifests...)
			w.Header().Set("Content-Type", string(types.OCIImageIndex))
			_ = json.NewEncoder(w).Encode(idx)
		})
	}
	reg := registrytest.New(t, others)
	priv, pub := registrytest.NewKey(t)
	digest := reg.PushChart(t, "charts/example:1.0.0")
	reg.Sign(t, "charts/example", digest, priv)

	if _, err := New([]Key{parseKey(t, pub)}).Artifact(context.Background(), reg.Host+"/charts/example:1.0.0"); err != nil {
		t.Error(err)
	}
}

func TestImageRefusesAnIndexWithoutPlatforms(t *testing.T) {
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	digest := reg.PushIndex(t, "example/app:1.0.0")
	reg.Sign(t, "example/app", digest, priv)
	_, err := New([]Key{parseKey(t, pub)}).Image(context.Background(), reg.Host+"/example/app:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "no runnable platform") {
		t.Errorf("got %v", err)
	}
}

func TestImageRefusesAnImageWithoutAPlatform(t *testing.T) {
	reg := registrytest.New(t)
	priv, pub := registrytest.NewKey(t)
	c := New([]Key{parseKey(t, pub)})
	for name, p := range map[string][2]string{"unknown": {"unknown", "unknown"}, "empty": {"", ""}, "no architecture": {"linux", ""}} {
		t.Run(name, func(t *testing.T) {
			ref := "example/app:" + strings.ReplaceAll(name, " ", "-")
			digest := reg.PushImageFor(t, ref, p[0], p[1])
			reg.Sign(t, "example/app", digest, priv)
			_, err := c.Image(context.Background(), reg.Host+"/"+ref)
			if err == nil || !strings.Contains(err.Error(), "not a runnable platform") {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestImageVerifiesTheIndexBeforeItsChildren(t *testing.T) {
	reg := registrytest.New(t)
	_, pub := registrytest.NewKey(t)
	amd64 := reg.PushImage(t, "example/app:amd64")
	child := v1.Descriptor{MediaType: types.DockerManifestSchema2, Digest: amd64, Size: 1, Platform: &v1.Platform{OS: "linux", Architecture: "arm64"}}
	reg.PushRawIndex(t, "example/app:unsigned", child)
	_, err := New([]Key{parseKey(t, pub)}).Image(context.Background(), reg.Host+"/example/app:unsigned")
	if err == nil || strings.Contains(err.Error(), "is for linux/amd64") || !strings.Contains(err.Error(), "is not signed") {
		t.Errorf("got %v", err)
	}
}
