package catalog

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func readTestdata(t *testing.T, dir, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "catalog", dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

var validators = map[string]func([]byte) ([]Violation, error){
	"ReleaseManifest": ValidateReleaseManifest,
	"Advisory":        ValidateAdvisory,
	"Publisher":       ValidatePublisher,
	"Catalog":         ValidateCatalog,
	"KeyList":         ValidateKeyList,
	"ConsentList":     ValidateConsentList,
	"CatalogIndex":    ValidateIndex,
}

func validateByKind(t *testing.T, raw []byte) []Violation {
	t.Helper()
	var head struct {
		Kind string `yaml:"kind"`
	}
	if err := yaml.Unmarshal(raw, &head); err != nil {
		t.Fatal(err)
	}
	validate, ok := validators[head.Kind]
	if !ok {
		t.Fatalf("no validator for kind %q", head.Kind)
	}
	violations, err := validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	return violations
}

func TestValidRecordsPass(t *testing.T) {
	files, err := os.ReadDir(filepath.Join("..", "..", "testdata", "catalog", "valid"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no valid records found: %v", err)
	}
	kinds := map[string]bool{}
	for _, file := range files {
		t.Run(file.Name(), func(t *testing.T) {
			raw := readTestdata(t, "valid", file.Name())
			if violations := validateByKind(t, raw); len(violations) != 0 {
				t.Fatalf("unexpected violations: %v", violations)
			}
			var head struct {
				Kind string `yaml:"kind"`
			}
			_ = yaml.Unmarshal(raw, &head)
			kinds[head.Kind] = true
		})
	}
	for kind := range validators {
		if !kinds[kind] {
			t.Errorf("no valid %s in testdata", kind)
		}
	}
}

func TestInvalidRecords(t *testing.T) {
	tests := map[string]string{
		"manifest-bad-digest.yaml":                      "/artifacts/image/digest",
		"manifest-image-ref-with-tag.yaml":              "/artifacts/image/ref",
		"manifest-bad-icon-media-type.yaml":             "/icon/mediaType",
		"manifest-icon-not-base64.yaml":                 "/icon/data",
		"manifest-bad-time.yaml":                        "/source/date",
		"manifest-local-time.yaml":                      "/source/date",
		"manifest-bad-version.yaml":                     "/version",
		"manifest-bad-change-type.yaml":                 "/changes/0/type",
		"manifest-bad-visibility.yaml":                  "/source/visibility",
		"manifest-bad-commit.yaml":                      "/source/commit",
		"manifest-descriptor-violation.yaml":            "/descriptor/metadata/lifecycle",
		"manifest-bad-key-id.yaml":                      "/signatures/image/keyId",
		"manifest-missing-created-by.yaml":              "/createdBy",
		"manifest-version-build-metadata.yaml":          "/version",
		"manifest-bad-chart-version.yaml":               "/artifacts/chart/version",
		"manifest-missing-image.yaml":                   "/artifacts/image",
		"manifest-missing-chart-signature.yaml":         "/signatures/chart",
		"manifest-missing-companion.yaml":               "/artifacts/companionImages",
		"manifest-missing-external.yaml":                "/artifacts/external",
		"manifest-other-external.yaml":                  "/artifacts/external/0/sha256",
		"manifest-operator-sha256-mismatch.yaml":        "/artifacts/operatorManifest/sha256",
		"manifest-other-chart.yaml":                     "/artifacts/chart/ref",
		"manifest-no-platforms.yaml":                    "/artifacts/image/platforms",
		"manifest-other-operator-manifest.yaml":         "/artifacts/operatorManifest/path",
		"manifest-id-mismatch.yaml":                     "/descriptor/metadata/id",
		"manifest-descriptor-bad-range.yaml":            "/descriptor/spec/compatibility/platform",
		"manifest-descriptor-empty-range.yaml":          "/descriptor/spec/compatibility/kubernetes",
		"advisory-yank-without-not-offered.yaml":        "/reader",
		"advisory-compatibility-bad-range.yaml":         "/action/compatibility/platform",
		"index-duplicate-key-id.json":                   "/keys/1/id",
		"advisory-unknown-action.yaml":                  "/action/type",
		"advisory-bad-range.yaml":                       "/affects",
		"advisory-empty-range.yaml":                     "/affects",
		"advisory-duplicate-reader.yaml":                "/reader",
		"advisory-unknown-reader.yaml":                  "/reader/1",
		"advisory-zero-number.yaml":                     "/number",
		"advisory-bad-time.yaml":                        "/published",
		"advisory-compatibility-without-platform.yaml":  "/action/compatibility/platform",
		"advisory-tested-with-empty.yaml":               "/action/testedWith",
		"advisory-bad-lifecycle.yaml":                   "/action/lifecycle",
		"publisher-bad-name.yaml":                       "/publisher",
		"publisher-partner-without-agreement.yaml":      "/agreement",
		"publisher-http-repository.yaml":                "/repositories/0",
		"publisher-credentials-in-repository.yaml":      "/repositories/0",
		"publisher-bad-support.yaml":                    "/support",
		"publisher-bad-time.yaml":                       "/approved",
		"publisher-rsa-key.yaml":                        "/keys/0",
		"publisher-no-keys.yaml":                        "/keys",
		"publisher-retired-key-bad-time.yaml":           "/retiredKeys/0/retired",
		"publisher-retired-key-bad-id.yaml":             "/retiredKeys/0/id",
		"publisher-key-current-and-retired.yaml":        "/retiredKeys/0/id",
		"publisher-repository-current-and-retired.yaml": "/retiredRepositories/0/repository",
		"catalog-bad-visibility.yaml":                   "/visibility",
		"catalog-bad-name.yaml":                         "/name",
		"keys-bad-valid-until.yaml":                     "/keys/0/validUntil",
		"keys-revoked-without-reason.yaml":              "/keys/0/revoked/reason",
		"keys-bad-id.yaml":                              "/keys/1/id",
		"consent-bad-date.yaml":                         "/entries/0/date",
		"consent-missing-approver.yaml":                 "/entries/0/approvedBy",
		"index-bad-sha256.json":                         "/products/0/releases/0/sha256",
		"index-path-escape.json":                        "/keys/0/path",
		"index-bad-release-version.json":                "/products/0/releases/0/version",
		"index-zero-serial.json":                        "/serial",
		"index-bad-key-time.json":                       "/keys/1/validFrom",
		"index-no-releases.json":                        "/products/1/releases",
		"keys-valid-until-at-valid-from.yaml":           "/keys/0/validUntil",
		"index-key-valid-until-before-valid-from.json":  "/keys/0/validUntil",
		"publisher-query-in-repository.yaml":            "/repositories/0",
		"consent-fragment-in-repository.yaml":           "/entries/0/repository",
		"manifest-installer-url-with-query.yaml":        "/artifacts/external/0/url",
		"manifest-repository-with-query.yaml":           "/source/repository",
		"manifest-operator-manifest-not-connector.yaml": "/artifacts/operatorManifest/content",
		"manifest-descriptor-secret-default.yaml":       "/descriptor/spec/deployment/kubernetes/parameters/0",
	}
	files, err := os.ReadDir(filepath.Join("..", "..", "testdata", "catalog", "invalid"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(tests) {
		t.Errorf("%d invalid files, %d tests", len(files), len(tests))
	}
	for file, want := range tests {
		t.Run(file, func(t *testing.T) {
			violations := validateByKind(t, readTestdata(t, "invalid", file))
			if len(violations) != 1 || violations[0].Path != want || violations[0].Message == "" {
				t.Fatalf("want one violation at %q, got %v", want, violations)
			}
		})
	}
}

func TestUnknownFieldsAreAccepted(t *testing.T) {
	m, err := ParseReleaseManifest(readTestdata(t, "valid", "release-manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	spec := m.Descriptor["spec"].(map[string]any)
	interfaces := spec["capabilities"].(map[string]any)["v2"].(map[string]any)["interfaces"].([]any)
	if code := interfaces[1].(map[string]any)["code"]; code != "quantumOracle" {
		t.Fatalf("capability code = %v", code)
	}
	if m.Artifacts.Image.Platforms[1].Arch != "arm64" || m.Signatures.Chart.KeyID == "" || m.Changes[0].Type != "migration" {
		t.Fatalf("manifest = %+v", m)
	}
}

func TestIconSize(t *testing.T) {
	valid := string(readTestdata(t, "valid", "release-manifest.yaml"))
	start := strings.Index(valid, "  data: ") + len("  data: ")
	end := start + strings.Index(valid[start:], "\n")
	svgOpen, svgClose := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16">`, "</svg>"
	largest := base64.StdEncoding.EncodeToString([]byte(svgOpen + strings.Repeat(" ", MaxIconSize-len(svgOpen)-len(svgClose)) + svgClose))
	tests := []struct {
		name, data string
		want       int
	}{
		{"exactly 64 KiB", largest, 0},
		{"two bytes over", strings.Repeat("A", 87384), 1},
		{"longer than the schema allows", strings.Repeat("A", 87388), 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			violations, err := ValidateReleaseManifest([]byte(valid[:start] + tt.data + valid[end:]))
			if err != nil {
				t.Fatal(err)
			}
			if len(violations) != tt.want {
				t.Fatalf("violations = %v", violations)
			}
			for _, v := range violations {
				if v.Path != "/icon/data" {
					t.Fatalf("violation at %s", v.Path)
				}
			}
		})
	}
}

func TestCarriedArtifactsNeedSignaturesWhetherDeclaredOrNot(t *testing.T) {
	m, err := ParseReleaseManifest(readTestdata(t, "valid", "release-manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	delete(m.Descriptor["spec"].(map[string]any), "deployment")
	m.Artifacts.CompanionImages = []CompanionImage{{Name: "example-sidecar", Image: Image{Platforms: m.Artifacts.Image.Platforms}}}
	m.Signatures = Signatures{CompanionImages: []CompanionSignature{{Name: "example-helper", KeyID: "sha256:ff"}}}
	var got []string
	for _, v := range checkReleaseManifest(m) {
		got = append(got, v.Path)
	}
	want := []string{"/signatures/image", "/signatures/chart", "/signatures/companionImages"}
	if !slices.Equal(got, want) {
		t.Fatalf("violations at %v, want %v", got, want)
	}
}

func TestCarriedImagesMustBeTheDeclaredRepositories(t *testing.T) {
	const helper = "registry.example.com/example/example-helper:1.0.0"
	tests := []struct {
		name, declared, companionRef string
		want                         []string
	}{
		{"same repositories at other tags", "registry.example.com/example/example-authority-connector:1.0", "registry.example.com/example/example-helper", nil},
		{"same repository by digest", "registry.example.com/example/example-authority-connector@sha256:" + strings.Repeat("e", 64), "registry.example.com/example/example-helper", nil},
		{"other image repository", "registry.example.com/example/other-connector:1.2.0", "registry.example.com/example/example-helper", []string{"/artifacts/image/ref"}},
		{"other companion repository", "registry.example.com/example/example-authority-connector", "registry.example.com/example/other-helper", []string{"/artifacts/companionImages/0/ref"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := ParseReleaseManifest(readTestdata(t, "valid", "release-manifest.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			k := m.Descriptor["spec"].(map[string]any)["deployment"].(map[string]any)["kubernetes"].(map[string]any)
			k["image"] = tt.declared
			k["companionImages"] = []any{helper}
			delete(k, "operator")
			m.Artifacts.OperatorManifest = nil
			m.Artifacts.CompanionImages = []CompanionImage{{Name: helper, Image: Image{Ref: tt.companionRef, Tag: "1.0.0", Platforms: m.Artifacts.Image.Platforms}}}
			m.Signatures.CompanionImages = []CompanionSignature{{Name: helper, KeyID: m.Signatures.Image.KeyID}}
			var got []string
			for _, v := range checkReleaseManifest(m) {
				got = append(got, v.Path)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("violations at %v, want %v", got, tt.want)
			}
		})
	}
}

func pemOf(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func TestParsePublicKey(t *testing.T) {
	ecKey := func(c elliptic.Curve) any {
		k, err := ecdsa.GenerateKey(c, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return &k.PublicKey
	}
	edKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p256 := pemOf(t, ecKey(elliptic.P256()))
	tests := []struct {
		name string
		pem  []byte
		want string
	}{
		{"P-256", p256, ""},
		{"P-384", pemOf(t, ecKey(elliptic.P384())), ""},
		{"P-521", pemOf(t, ecKey(elliptic.P521())), ""},
		{"Ed25519", pemOf(t, edKey), "not an ECDSA key"},
		{"P-224", pemOf(t, ecKey(elliptic.P224())), "weaker than P-256"},
		{"not PEM", []byte("hello"), "not a PEM public key"},
		{"private key block", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte{1}}), "not a PEM public key"},
		{"two blocks", append(append([]byte{}, p256...), p256...), "more than one"},
		{"bad DER", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte{1, 2}}), "parse public key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParsePublicKey(tt.pem)
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestTimes(t *testing.T) {
	tests := map[string]bool{
		"2026-12-01T08:00:00Z":      true,
		"2026-12-01T08:00:00.123Z":  true,
		"2026-12-01T08:00:00+00:00": false,
		"2026-12-01T08:00:00":       false,
		"2026-12-01":                false,
		"2026-02-30T08:00:00Z":      false,
	}
	for value, ok := range tests {
		if got := len(checkTime(nil, value, "t")) == 0; got != ok {
			t.Errorf("%q: accepted %v, want %v", value, got, ok)
		}
	}
}

func TestIndexMarshalsInFieldOrderWithoutEmptyOptionalFields(t *testing.T) {
	raw := readTestdata(t, "valid", "index.json")
	index, err := ParseIndex(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if string(append(out, '\n')) != string(raw) {
		t.Fatalf("index.json does not round-trip:\n%s", out)
	}
}

func TestParseRecords(t *testing.T) {
	a, err := ParseAdvisory(readTestdata(t, "valid", "advisory-compatibility.yaml"))
	if err != nil || a.Action.Compatibility == nil || a.Action.Compatibility.Architectures[0] != "amd64" || a.Revision != 2 {
		t.Fatalf("advisory = %+v, %v", a, err)
	}
	p, err := ParsePublisher(readTestdata(t, "valid", "publisher-partner.yaml"))
	if err != nil || p.Agreement == "" || len(p.Keys) != 1 {
		t.Fatalf("publisher = %+v, %v", p, err)
	}
	c, err := ParseCatalog(readTestdata(t, "valid", "catalog.yaml"))
	if err != nil || c.Visibility != "public" {
		t.Fatalf("catalog = %+v, %v", c, err)
	}
	k, err := ParseKeyList(readTestdata(t, "valid", "keys.yaml"))
	if err != nil || k.Keys[0].Revoked == nil || k.Keys[1].ValidUntil != "" {
		t.Fatalf("keys = %+v, %v", k, err)
	}
	l, err := ParseConsentList(readTestdata(t, "valid", "consent.yaml"))
	if err != nil || l.Entries[0].ApprovedBy != "catalog-maintainer" {
		t.Fatalf("consent = %+v, %v", l, err)
	}
}

func TestParseIndexIsCaseSensitive(t *testing.T) {
	raw := []byte(`{"keys": [{"id": "catalog-2026", "revoked": {"date": "2026-12-01T00:00:00Z", "reason": "Key leaked."}, "Revoked": null}]}`)
	index, err := ParseIndex(raw)
	if err != nil || index.Keys[0].Revoked == nil {
		t.Fatalf("index %+v, err %v", index, err)
	}
}

func TestDuplicateMembersAreRefused(t *testing.T) {
	raw := []byte(`{"serial": 1, "serial": 2}`)
	if _, err := ParseIndex(raw); err == nil {
		t.Error("ParseIndex accepted a duplicate member")
	}
	if _, err := ValidateIndex(raw); err == nil {
		t.Error("ValidateIndex accepted a duplicate member")
	}
}

func TestBuildIndexValidatesTheIndexBeforeReturningIt(t *testing.T) {
	_, _, err := serialize(&Index{APIVersion: apiVersion, Kind: "CatalogIndex", Catalog: "example-catalog", Visibility: "public"}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "/keys") {
		t.Fatalf("got %v", err)
	}
}

func TestNotParsableIsAnError(t *testing.T) {
	raw := []byte("key: [unclosed")
	if _, err := ParseReleaseManifest(raw); err == nil {
		t.Fatal("ParseReleaseManifest accepted invalid YAML")
	}
	if _, err := ValidateAdvisory(raw); err == nil {
		t.Fatal("ValidateAdvisory accepted invalid YAML")
	}
	if _, err := ParseIndex(raw); err == nil {
		t.Fatal("ParseIndex accepted invalid JSON")
	}
}

func TestWrongShapeSkipsGoChecks(t *testing.T) {
	violations, err := ValidatePublisher([]byte("apiVersion: catalog.otilm.com/v1\nkind: Publisher\nkeys: notalist\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range violations {
		if v.Path == "/keys" {
			return
		}
	}
	t.Fatalf("no violation at /keys in %v", violations)
}

func TestRecordsHoldExactlyOneDocument(t *testing.T) {
	valid := readTestdata(t, "valid", "catalog.yaml")
	for name, raw := range map[string][]byte{
		"two documents": append(append([]byte{}, valid...), []byte("---\nname: other-catalog\n")...),
		"empty":         nil,
	} {
		if _, err := ParseCatalog(raw); err == nil {
			t.Errorf("%s: ParseCatalog passed", name)
		}
		if _, err := ValidateCatalog(raw); err == nil {
			t.Errorf("%s: ValidateCatalog passed", name)
		}
	}
}

func TestVerifyBlobDigestAlgorithms(t *testing.T) {
	data := []byte("index content\n")
	bundle := func(key *ecdsa.PrivateKey, h crypto.Hash, algorithm string) []byte {
		hasher := h.New()
		hasher.Write(data)
		digest := hasher.Sum(nil)
		sig, err := ecdsa.SignASN1(rand.Reader, key, digest)
		if err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(map[string]any{
			"mediaType":        bundleMediaType,
			"messageSignature": map[string]any{"messageDigest": map[string]any{"algorithm": algorithm, "digest": digest}, "signature": sig},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	tests := []struct {
		name      string
		curve     elliptic.Curve
		hash      crypto.Hash
		algorithm string
		ok        bool
	}{
		{"P-256 with SHA-256", elliptic.P256(), crypto.SHA256, "SHA2_256", true},
		{"P-384 with SHA-384", elliptic.P384(), crypto.SHA384, "SHA2_384", true},
		{"P-521 with SHA-512", elliptic.P521(), crypto.SHA512, "SHA2_512", true},
		{"SHA-384 named SHA2_256", elliptic.P384(), crypto.SHA384, "SHA2_256", false},
		{"unknown algorithm", elliptic.P256(), crypto.SHA256, "SHA3_256", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key, err := ecdsa.GenerateKey(tt.curve, rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			if err := verifyBlob(&key.PublicKey, data, bundle(key, tt.hash, tt.algorithm)); (err == nil) != tt.ok {
				t.Fatalf("err = %v, want ok %v", err, tt.ok)
			}
		})
	}
}

func TestIconContentMustMatchItsMediaType(t *testing.T) {
	valid := string(readTestdata(t, "valid", "release-manifest.yaml"))
	icon := func(mediaType, svg string) []byte {
		return []byte(strings.Replace(strings.Replace(valid, "mediaType: image/svg+xml", "mediaType: "+mediaType, 1),
			valid[strings.Index(valid, "  data: "):strings.Index(valid, "\nartifacts:")],
			"  data: "+base64.StdEncoding.EncodeToString([]byte(svg)), 1))
	}
	square := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16">%s</svg>`
	for name, raw := range map[string][]byte{
		"script in an SVG":    icon("image/svg+xml", fmt.Sprintf(square, "<script>alert(1)</script>")),
		"SVG labelled PNG":    icon("image/png", fmt.Sprintf(square, "")),
		"event attribute":     icon("image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" onload="alert(1)"/>`),
		"not an image at all": icon("image/svg+xml", "plain text"),
	} {
		t.Run(name, func(t *testing.T) {
			violations, err := ValidateReleaseManifest(raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(violations) != 1 || violations[0].Path != "/icon/data" {
				t.Fatalf("violations = %v", violations)
			}
		})
	}
}

func TestPlatformsMustCoverTheDeclaredArchitectures(t *testing.T) {
	const helper = "registry.example.com/example/example-helper:1.0.0"
	amd64 := []Platform{{OS: "linux", Arch: "amd64", Digest: "sha256:" + strings.Repeat("c", 64)}}
	both := append(slices.Clone(amd64), Platform{OS: "linux", Arch: "arm64", Digest: "sha256:" + strings.Repeat("d", 64)})
	tests := []struct {
		name             string
		image, companion []Platform
		want             []string
	}{
		{"all covered", both, both, nil},
		{"image lacks one", amd64, both, []string{"/artifacts/image/platforms"}},
		{"companion lacks one", both, amd64, []string{"/artifacts/companionImages/0/platforms"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := ParseReleaseManifest(readTestdata(t, "valid", "release-manifest.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			m.Descriptor["spec"].(map[string]any)["deployment"].(map[string]any)["kubernetes"].(map[string]any)["companionImages"] = []any{helper}
			m.Artifacts.Image.Platforms = tt.image
			m.Artifacts.CompanionImages = []CompanionImage{{Name: helper, Image: Image{Ref: "registry.example.com/example/example-helper", Tag: "1.0.0", Platforms: tt.companion}}}
			m.Signatures.CompanionImages = []CompanionSignature{{Name: helper, KeyID: m.Signatures.Image.KeyID}}
			var got []string
			for _, v := range checkReleaseManifest(m) {
				got = append(got, v.Path)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("violations at %v, want %v", got, tt.want)
			}
		})
	}
}
