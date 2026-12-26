package catalog

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/OmniTrustILM/connector-standard/internal/compat"
	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
	"github.com/OmniTrustILM/connector-standard/internal/rules"
	"github.com/OmniTrustILM/connector-standard/internal/schemacheck"
	"github.com/google/go-containerregistry/pkg/name"
	"go.yaml.in/yaml/v3"
)

// MaxIconSize is the largest icon a release manifest may carry, in bytes.
const MaxIconSize = 65536

const iconDataPath = "/icon/data"

// ParsePublicKey reads a PEM public key and accepts only ECDSA on P-256 or a
// larger NIST curve.
func ParsePublicKey(data []byte) (*ecdsa.PublicKey, error) {
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, errors.New("not a PEM public key")
	}
	if strings.TrimSpace(string(rest)) != "" {
		return nil, errors.New("more than one PEM block")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse public key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("a %T is not an ECDSA key", parsed)
	}
	if key.Curve.Params().BitSize < 256 {
		return nil, fmt.Errorf("curve %s is weaker than P-256", key.Curve.Params().Name)
	}
	return key, nil
}

// KeyFingerprint returns the id of a signing key: sha256: and the hex sha256
// of the key in PKIX DER form.
func KeyFingerprint(key *ecdsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func fingerprintPEM(data []byte) (string, error) {
	key, err := ParsePublicKey(data)
	if err != nil {
		return "", err
	}
	return KeyFingerprint(key)
}

func checkReleaseManifest(m *ReleaseManifest) []Violation {
	out := checkVersion(nil, m.Version, "version")
	out = checkTime(out, m.Source.Date, "source", "date")
	spec := declaredSpec(m.Descriptor)
	out = checkDeclaredArtifacts(out, m, spec.Deployment.Kubernetes)
	out = checkDeclaredExternal(out, m.Artifacts.External, spec.Deployment.External)
	out = checkArchitectures(out, m.Artifacts, spec.Compatibility.Architectures)
	out = checkRanges(out, spec.Compatibility, "descriptor", "spec", "compatibility")
	out = checkArtifactSignatures(out, m)
	out = checkEmbeddedContent(out, m, spec.Deployment)
	if metadata, _ := m.Descriptor["metadata"].(map[string]any); metadata != nil && metadata["id"] != m.ID {
		out = append(out, Violation{Path: "/descriptor/metadata/id", Message: fmt.Sprintf("is not the manifest id %s", m.ID)})
	}
	if c := m.Artifacts.Chart; c != nil && c.Version != "" {
		if _, err := semver.StrictNewVersion(c.Version); err != nil {
			out = append(out, Violation{Path: "/artifacts/chart/version", Message: fmt.Sprintf("%q is not a semantic version", c.Version)})
		}
	}
	if om := m.Artifacts.OperatorManifest; om != nil && sha256Hex([]byte(om.Content)) != om.SHA256 {
		out = append(out, Violation{Path: "/artifacts/operatorManifest/sha256", Message: "is not the sha256 of content"})
	}
	if m.Icon != nil && m.Icon.Data != "" {
		decoded, err := base64.StdEncoding.DecodeString(m.Icon.Data)
		switch {
		case err != nil:
			out = append(out, Violation{Path: iconDataPath, Message: "not base64: " + err.Error()})
		case len(decoded) > MaxIconSize:
			out = append(out, Violation{Path: iconDataPath, Message: fmt.Sprintf("icon is %d bytes, more than %d", len(decoded), MaxIconSize)})
		default:
			if err := rules.CheckIconData(m.Icon.MediaType, decoded); err != nil {
				out = append(out, Violation{Path: iconDataPath, Message: err.Error()})
			}
		}
	}
	return out
}

// checkEmbeddedContent applies DESC-004 to the deployment d of the embedded
// descriptor and DEPLOY-002 to the embedded operator manifest.
func checkEmbeddedContent(out []Violation, m *ReleaseManifest, d descriptor.Deployment) []Violation {
	for _, f := range rules.SecretBindingFindings(&descriptor.Descriptor{Spec: descriptor.Spec{Deployment: d}}) {
		out = append(out, Violation{Path: "/descriptor" + f.Path, Message: f.Message})
	}
	if om := m.Artifacts.OperatorManifest; om != nil && d.Kubernetes != nil {
		for _, f := range rules.OperatorManifestFindings([]byte(om.Content), d.Kubernetes) {
			out = append(out, Violation{Path: "/artifacts/operatorManifest/content", Message: f.Message})
		}
	}
	return out
}

// checkDeclaredArtifacts requires the artifacts that the descriptor's
// Kubernetes deployment k declares.
func checkDeclaredArtifacts(out []Violation, m *ReleaseManifest, k *descriptor.Kubernetes) []Violation {
	if k == nil {
		return out
	}
	missing := func(present bool, at ...string) {
		if !present {
			out = append(out, Violation{Path: schemacheck.Pointer(at...), Message: "the descriptor declares it, the manifest does not carry it"})
		}
	}
	elsewhere := func(ref, declared string, at ...string) {
		if repository(ref) != repository(declared) {
			out = append(out, Violation{Path: schemacheck.Pointer(at...), Message: fmt.Sprintf("%s is not the repository of the declared image %s", ref, declared)})
		}
	}
	if k.Image != "" {
		missing(m.Artifacts.Image != nil, "artifacts", "image")
		if m.Artifacts.Image != nil {
			elsewhere(m.Artifacts.Image.Ref, k.Image, "artifacts", "image", "ref")
		}
	}
	if k.Chart.Name != "" || k.Chart.Path != "" {
		missing(m.Artifacts.Chart != nil, "artifacts", "chart")
	}
	if k.Operator.Manifest != "" {
		missing(m.Artifacts.OperatorManifest != nil, "artifacts", "operatorManifest")
	}
	out = checkDeclaredNames(out, k, m.Artifacts)
	for _, c := range k.CompanionImages {
		i := slices.IndexFunc(m.Artifacts.CompanionImages, func(i CompanionImage) bool { return i.Name == c })
		missing(i >= 0, "artifacts", "companionImages")
		if i >= 0 {
			elsewhere(m.Artifacts.CompanionImages[i].Ref, c, "artifacts", "companionImages", strconv.Itoa(i), "ref")
		}
	}
	return out
}

// checkDeclaredNames requires the chart the descriptor names and the operator
// manifest at the path it declares.
func checkDeclaredNames(out []Violation, k *descriptor.Kubernetes, a Artifacts) []Violation {
	if c := a.Chart; c != nil && k.Chart.Name != "" && path.Base(c.Ref) != k.Chart.Name {
		out = append(out, Violation{Path: "/artifacts/chart/ref", Message: fmt.Sprintf("%s is not the declared chart %s", c.Ref, k.Chart.Name)})
	}
	if o := a.OperatorManifest; o != nil && k.Operator.Manifest != "" && o.Path != k.Operator.Manifest {
		out = append(out, Violation{Path: "/artifacts/operatorManifest/path", Message: fmt.Sprintf("%s is not the declared operator manifest %s", o.Path, k.Operator.Manifest)})
	}
	return out
}

// checkDeclaredExternal requires every installer of the descriptor's external
// deployment ext, with the URL, sha256 and signing it declares. A value it
// leaves out is known only at the release and is not compared.
func checkDeclaredExternal(out []Violation, carried []ExternalArtifact, ext *descriptor.External) []Violation {
	if ext == nil {
		return out
	}
	for _, a := range ext.Artifacts {
		i := slices.IndexFunc(carried, func(c ExternalArtifact) bool { return c.Name == a.Name })
		if i < 0 {
			out = append(out, Violation{Path: "/artifacts/external", Message: fmt.Sprintf("the descriptor declares %s, the manifest does not carry it", a.Name)})
			continue
		}
		out = checkExternalFields(out, carried[i], a, strconv.Itoa(i))
	}
	return out
}

func checkExternalFields(out []Violation, c ExternalArtifact, a descriptor.Artifact, i string) []Violation {
	signed := ""
	if a.Signed != nil {
		signed = strconv.FormatBool(*a.Signed)
	}
	for _, f := range []struct {
		field          string
		carried, wants string
	}{
		{"url", c.URL, a.URL},
		{"sha256", c.SHA256, a.SHA256},
		{"signed", strconv.FormatBool(c.Signed), signed},
	} {
		if f.wants != "" && f.carried != f.wants {
			out = append(out, Violation{Path: schemacheck.Pointer("artifacts", "external", i, f.field), Message: fmt.Sprintf("%s is not the declared %s", f.carried, f.wants)})
		}
	}
	return out
}

// repository returns the repository of an image reference without its tag or
// digest.
func repository(ref string) string {
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return ref
	}
	return parsed.Context().Name()
}

// checkArtifactSignatures requires a signature for every image, companion
// image and chart the manifest carries.
func checkArtifactSignatures(out []Violation, m *ReleaseManifest) []Violation {
	unsigned := func(signed bool, at ...string) {
		if !signed {
			out = append(out, Violation{Path: schemacheck.Pointer(at...), Message: "the manifest carries the artifact without its signature"})
		}
	}
	if m.Artifacts.Image != nil {
		unsigned(m.Signatures.Image != nil, "signatures", "image")
	}
	if m.Artifacts.Chart != nil {
		unsigned(m.Signatures.Chart != nil, "signatures", "chart")
	}
	for _, c := range m.Artifacts.CompanionImages {
		unsigned(slices.ContainsFunc(m.Signatures.CompanionImages, func(s CompanionSignature) bool { return s.Name == c.Name }), "signatures", "companionImages")
	}
	return out
}

// checkArchitectures requires a linux platform of every declared architecture
// in the image and in each companion image the manifest carries.
func checkArchitectures(out []Violation, a Artifacts, archs []string) []Violation {
	lacking := func(img Image, at ...string) {
		for _, arch := range archs {
			if !slices.ContainsFunc(img.Platforms, func(p Platform) bool { return p.OS == "linux" && p.Arch == arch }) {
				out = append(out, Violation{Path: schemacheck.Pointer(at...), Message: fmt.Sprintf("lacks linux/%s, a declared architecture", arch)})
			}
		}
	}
	if a.Image != nil {
		lacking(*a.Image, "artifacts", "image", "platforms")
	}
	for i, c := range a.CompanionImages {
		lacking(c.Image, "artifacts", "companionImages", strconv.Itoa(i), "platforms")
	}
	return out
}

type spec struct {
	Compatibility descriptor.Compatibility `yaml:"compatibility"`
	Deployment    descriptor.Deployment    `yaml:"deployment"`
}

// declaredSpec returns the spec of a descriptor, empty when it has none.
func declaredSpec(d map[string]any) spec {
	var doc struct {
		Spec spec `yaml:"spec"`
	}
	raw, err := yaml.Marshal(d)
	if err != nil || yaml.Unmarshal(raw, &doc) != nil {
		return spec{}
	}
	return doc.Spec
}

func checkAdvisory(a *Advisory) []Violation {
	var out []Violation
	if a.Affects != "" {
		if err := compat.CheckAffectedRange(a.Affects); err != nil {
			out = append(out, Violation{Path: "/affects", Message: err.Error()})
		}
	}
	if c := a.Action.Compatibility; c != nil {
		out = checkRanges(out, *c, "action", "compatibility")
	}
	return checkTime(out, a.Published, "published")
}

// checkRanges requires the platform, operator and kubernetes ranges of c that
// are set to be version ranges some version satisfies.
func checkRanges(out []Violation, c descriptor.Compatibility, at ...string) []Violation {
	for _, r := range []struct{ field, expr string }{{"platform", c.Platform}, {"operator", c.Operator}, {"kubernetes", c.Kubernetes}} {
		if r.expr == "" {
			continue
		}
		if err := compat.CheckRange(r.expr); err != nil {
			out = append(out, Violation{Path: schemacheck.Pointer(append(at, r.field)...), Message: err.Error()})
		}
	}
	return out
}

func checkPublisher(p *Publisher) []Violation {
	out := checkTime(nil, p.Approved, "approved")
	var current []string
	for i, key := range p.Keys {
		id, err := fingerprintPEM([]byte(key))
		if err != nil {
			out = append(out, Violation{Path: schemacheck.Pointer("keys", strconv.Itoa(i)), Message: err.Error()})
		}
		current = append(current, id)
	}
	for i, k := range p.RetiredKeys {
		out = checkTime(out, k.Retired, "retiredKeys", strconv.Itoa(i), "retired")
		if slices.Contains(current, k.ID) {
			out = append(out, Violation{Path: schemacheck.Pointer("retiredKeys", strconv.Itoa(i), "id"), Message: fmt.Sprintf("key %s is both current and retired", k.ID)})
		}
	}
	return checkRetiredRepositories(out, p)
}

func checkRetiredRepositories(out []Violation, p *Publisher) []Violation {
	for i, r := range p.RetiredRepositories {
		out = checkTime(out, r.Retired, "retiredRepositories", strconv.Itoa(i), "retired")
		if slices.ContainsFunc(p.Repositories, sameRepository(r.Repository)) {
			out = append(out, Violation{Path: schemacheck.Pointer("retiredRepositories", strconv.Itoa(i), "repository"), Message: fmt.Sprintf("repository %s is both current and retired", r.Repository)})
		}
	}
	return out
}

func checkKeyList(l *KeyList) []Violation {
	var out []Violation
	for i, k := range l.Keys {
		out = checkValidity(out, k.ValidFrom, k.ValidUntil, k.Revoked, "keys", strconv.Itoa(i))
	}
	return out
}

func checkConsentList(l *ConsentList) []Violation {
	var out []Violation
	for i, e := range l.Entries {
		out = checkTime(out, e.Date, "entries", strconv.Itoa(i), "date")
	}
	return out
}

func checkIndex(index *Index) []Violation {
	var out []Violation
	ids := map[string]bool{}
	for i, k := range index.Keys {
		out = checkValidity(out, k.ValidFrom, k.ValidUntil, k.Revoked, "keys", strconv.Itoa(i))
		if ids[k.ID] {
			out = append(out, Violation{Path: schemacheck.Pointer("keys", strconv.Itoa(i), "id"), Message: fmt.Sprintf("key %s is listed twice", k.ID)})
		}
		ids[k.ID] = true
	}
	for i, p := range index.Products {
		for j, r := range p.Releases {
			out = checkVersion(out, r.Version, "products", strconv.Itoa(i), "releases", strconv.Itoa(j), "version")
		}
	}
	return out
}

// checkValidity also requires validUntil, when set, to be after validFrom: a
// key valid until its start is valid at no instant.
func checkValidity(out []Violation, from, until string, revoked *Revocation, at ...string) []Violation {
	out = checkTime(out, from, append(at, "validFrom")...)
	out = checkTime(out, until, append(at, "validUntil")...)
	start, errFrom := time.Parse(time.RFC3339, from)
	end, errUntil := time.Parse(time.RFC3339, until)
	if errFrom == nil && errUntil == nil && !end.After(start) {
		out = append(out, Violation{Path: schemacheck.Pointer(append(at, "validUntil")...), Message: fmt.Sprintf("%s is not after validFrom %s", until, from)})
	}
	if revoked != nil {
		out = checkTime(out, revoked.Date, append(at, "revoked", "date")...)
	}
	return out
}

// checkTime accepts an RFC 3339 time in UTC; an empty value is left to the schema.
func checkTime(out []Violation, value string, at ...string) []Violation {
	if value == "" {
		return out
	}
	if _, err := time.Parse(time.RFC3339, value); err != nil || !strings.HasSuffix(value, "Z") {
		out = append(out, Violation{Path: schemacheck.Pointer(at...), Message: fmt.Sprintf("%q is not an RFC 3339 time in UTC", value)})
	}
	return out
}

// checkVersion accepts a semantic version without a leading "v" and without
// build metadata; an empty value is left to the schema.
func checkVersion(out []Violation, value string, at ...string) []Violation {
	if value == "" {
		return out
	}
	v, err := semver.StrictNewVersion(value)
	switch {
	case err != nil:
		out = append(out, Violation{Path: schemacheck.Pointer(at...), Message: fmt.Sprintf("%q is not a semantic version", value)})
	case v.Metadata() != "":
		out = append(out, Violation{Path: schemacheck.Pointer(at...), Message: fmt.Sprintf("%q carries build metadata, which a release version may not", value)})
	}
	return out
}
