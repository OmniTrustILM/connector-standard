package rules

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

func repoContext(t *testing.T, dir string) *Context {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, descriptor.FileName))
	if err != nil {
		t.Fatal(err)
	}
	d, err := descriptor.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &Context{Dir: dir, Raw: raw, Descriptor: d}
}

// copyRepo copies a fixture repository into a temporary directory.
func copyRepo(t *testing.T, name string) string {
	t.Helper()
	dst := t.TempDir()
	src := filepath.Join("../../testdata/repos", name)
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestLayoutMinimalRepoPasses(t *testing.T) {
	ctx := repoContext(t, "../../testdata/repos/minimal")
	for _, id := range []string{"LAYOUT-001", "LAYOUT-002", "DOCS-001", "DESC-005"} {
		if got := check(t, id, ctx); len(got) != 0 {
			t.Errorf("%s: %v", id, got)
		}
	}
	findings, err := Run(ctx, Latest)
	if err != nil || len(findings) != 0 {
		t.Errorf("Run: %v %v", findings, err)
	}
}

func TestLayoutSecondDescriptorFails(t *testing.T) {
	ctx := repoContext(t, "../../testdata/repos/two-descriptors")
	got := check(t, "LAYOUT-001", ctx)
	if len(got) != 1 || got[0].Path != "sub/connector.yaml" || got[0].Severity != Error {
		t.Fatalf("got %v", got)
	}
}

func TestLayoutRootDescriptorMissing(t *testing.T) {
	dir := copyRepo(t, "minimal")
	ctx := repoContext(t, dir)
	if err := os.Remove(filepath.Join(dir, "connector.yaml")); err != nil {
		t.Fatal(err)
	}
	got := check(t, "LAYOUT-001", ctx)
	if len(got) != 1 || got[0].Path != "connector.yaml" {
		t.Fatalf("got %v", got)
	}
}

func TestLayoutThroughSymlinkedRoot(t *testing.T) {
	dir := copyRepo(t, "minimal")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "connector.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "repo")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	ctx := repoContext(t, link)
	got := check(t, "LAYOUT-001", ctx)
	if len(got) != 1 || got[0].Path != "sub/connector.yaml" {
		t.Fatalf("got %v", got)
	}
}

func TestLayoutDoesNotFollowSymlinksInsideTheTree(t *testing.T) {
	dir := copyRepo(t, "minimal")
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "connector.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if got := check(t, "LAYOUT-001", repoContext(t, dir)); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestResolveInsideRelativeRootWithAbsoluteSymlink(t *testing.T) {
	dir := copyRepo(t, "minimal")
	if err := os.Symlink(filepath.Join(dir, "README.md"), filepath.Join(dir, "readme-link")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if _, err := resolveInside(".", "readme-link"); err != nil {
		t.Fatal(err)
	}
}

func TestLayoutSkipsDependencyDirectories(t *testing.T) {
	dir := copyRepo(t, "minimal")
	ctx := repoContext(t, dir)
	for _, skipped := range []string{".git", "node_modules", "vendor"} {
		p := filepath.Join(dir, skipped, "x")
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "connector.yaml"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := check(t, "LAYOUT-001", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestLayoutReadmeAndDockerfile(t *testing.T) {
	dir := copyRepo(t, "minimal")
	ctx := repoContext(t, dir)
	os.Remove(filepath.Join(dir, "README.md"))
	os.Remove(filepath.Join(dir, "Dockerfile"))
	got := check(t, "LAYOUT-002", ctx)
	if len(got) != 2 || got[0].Path != "README.md" || got[1].Path != "Dockerfile" {
		t.Fatalf("got %v", got)
	}
	ctx.Descriptor = nil
	if got := check(t, "LAYOUT-002", ctx); len(got) != 1 || got[0].Path != "README.md" {
		t.Errorf("nil descriptor: %v", got)
	}
}

func TestDockerfileNotNeededForExternalOnly(t *testing.T) {
	dir := copyRepo(t, "minimal")
	ctx := repoContext(t, dir)
	os.Remove(filepath.Join(dir, "Dockerfile"))
	ctx.Descriptor.Spec.Deployment = descriptor.Deployment{External: &descriptor.External{}}
	if got := check(t, "LAYOUT-002", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDocsPageAsFolderWithIndex(t *testing.T) {
	dir := copyRepo(t, "minimal")
	ctx := repoContext(t, dir)
	site := filepath.Join(dir, "docs/site")
	os.Remove(filepath.Join(site, "deployment.md"))
	if err := os.MkdirAll(filepath.Join(site, "deployment"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "deployment/index.md"), []byte("# d\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := check(t, "DOCS-001", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDocsMissingPageNamesIt(t *testing.T) {
	dir := copyRepo(t, "minimal")
	ctx := repoContext(t, dir)
	os.Remove(filepath.Join(dir, "docs/site/integration-guide.md"))
	got := check(t, "DOCS-001", ctx)
	if len(got) != 1 || !strings.Contains(got[0].Message, "integration-guide") || got[0].Path != "/spec/docs/path" {
		t.Fatalf("got %v", got)
	}
}

func TestDocsPageMustBeRegularFileInside(t *testing.T) {
	dir := copyRepo(t, "minimal")
	ctx := repoContext(t, dir)
	page := filepath.Join(dir, "docs/site/overview.md")
	outside := filepath.Join(t.TempDir(), "overview.md")
	if err := os.Rename(page, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, page); err != nil {
		t.Fatal(err)
	}
	got := check(t, "DOCS-001", ctx)
	if len(got) != 1 || !strings.Contains(got[0].Message, "overview") {
		t.Fatalf("symlink out of the repository accepted: %v", got)
	}
	os.Remove(page)
	if err := os.Symlink("deployment.md", page); err != nil {
		t.Fatal(err)
	}
	if got := check(t, "DOCS-001", ctx); len(got) != 0 {
		t.Errorf("symlink inside the repository rejected: %v", got)
	}
}

func TestDocsPathOutsideRepository(t *testing.T) {
	ctx := repoContext(t, copyRepo(t, "minimal"))
	for _, p := range []string{"../docs", "/etc", "nowhere"} {
		ctx.Descriptor.Spec.Docs.Path = p
		got := check(t, "DOCS-001", ctx)
		if len(got) != 1 || got[0].Path != "/spec/docs/path" {
			t.Errorf("%s: got %v", p, got)
		}
	}
	ctx.Descriptor = nil
	if got := check(t, "DOCS-001", ctx); len(got) != 0 {
		t.Errorf("nil descriptor: %v", got)
	}
}

func installIcon(t *testing.T, fixture, as string) *Context {
	t.Helper()
	dir := t.TempDir()
	b, err := os.ReadFile(filepath.Join("../../testdata/icons", fixture))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, as), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return &Context{Dir: dir, Descriptor: &descriptor.Descriptor{Metadata: descriptor.Metadata{Icon: as}}}
}

func TestIcon(t *testing.T) {
	tests := []struct {
		name    string
		fixture string
		as      string
		want    string // substring of the message; empty means the icon passes
	}{
		{"svg", "ok.svg", "icon.svg", ""},
		{"png", "ok.png", "icon.png", ""},
		{"wide png", "wide.png", "icon.png", "square"},
		{"wide svg", "wide.svg", "icon.svg", "square"},
		{"too big", "big.svg", "icon.svg", "65536"},
		{"script", "script.svg", "icon.svg", "script"},
		{"event attribute", "onload.svg", "icon.svg", "onload"},
		{"external reference", "external-href.svg", "icon.svg", "external"},
		{"gif", "icon.gif", "icon.gif", ".svg or .png"},
		{"missing", "ok.svg", "other.svg", "does not exist"},
		{"directory", "ok.svg", "other.svg", "regular file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := installIcon(t, tt.fixture, tt.as)
			switch tt.name {
			case "missing":
				ctx.Descriptor.Metadata.Icon = "icon.svg"
			case "directory":
				if err := os.Mkdir(filepath.Join(ctx.Dir, "dir.svg"), 0o755); err != nil {
					t.Fatal(err)
				}
				ctx.Descriptor.Metadata.Icon = "dir.svg"
			}
			got := check(t, "DESC-005", ctx)
			if tt.want == "" {
				if len(got) != 0 {
					t.Fatalf("got %v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Path != "/metadata/icon" || got[0].Severity != Error || !strings.Contains(got[0].Message, tt.want) {
				t.Fatalf("got %v, want message containing %q", got, tt.want)
			}
		})
	}
}

func TestIconNotDeclaredPasses(t *testing.T) {
	ctx := &Context{Dir: t.TempDir(), Descriptor: &descriptor.Descriptor{}}
	if got := check(t, "DESC-005", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	ctx.Descriptor = nil
	if got := check(t, "DESC-005", ctx); len(got) != 0 {
		t.Errorf("nil descriptor: %v", got)
	}
}

func TestIconOutsideRepository(t *testing.T) {
	ctx := installIcon(t, "ok.svg", "icon.svg")
	outside := filepath.Join(t.TempDir(), "outside.svg")
	b, _ := os.ReadFile(filepath.Join(ctx.Dir, "icon.svg"))
	if err := os.WriteFile(outside, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ctx.Dir, "link.svg")); err != nil {
		t.Fatal(err)
	}
	for _, icon := range []string{"../outside.svg", "link.svg", "/etc/outside.svg"} {
		ctx.Descriptor.Metadata.Icon = icon
		got := check(t, "DESC-005", ctx)
		if len(got) != 1 || got[0].Path != "/metadata/icon" || !strings.Contains(got[0].Message, "inside the repository") {
			t.Errorf("%s: got %v", icon, got)
		}
	}
}

func TestSVGShapes(t *testing.T) {
	const ns = `xmlns="http://www.w3.org/2000/svg"`
	tests := []struct {
		name, svg, want string
	}{
		{"width and height", `<svg ` + ns + ` width="32px" height="32"/>`, ""},
		{"unequal width and height", `<svg ` + ns + ` width="32" height="16"/>`, "square"},
		{"no size", `<svg ` + ns + `/>`, "viewBox"},
		{"bad viewBox", `<svg ` + ns + ` viewBox="0 0 a"/>`, "four numbers"},
		{"entity", `<!DOCTYPE svg [<!ENTITY x "y">]><svg ` + ns + ` viewBox="0 0 1 1"/>`, "entities"},
		{"not svg", `<html/>`, "root element"},
		{"not xml", `<svg`, "not a valid SVG"},
		{"empty", ``, "no root"},
		{"data uri", `<svg ` + ns + ` viewBox="0 0 1 1"><image href="data:image/png;base64,AAAA"/></svg>`, "external"},
		{"upper case handler", `<svg ` + ns + ` viewBox="0 0 1 1" ONCLICK="x"/>`, "ONCLICK"},
		{"viewBox with tabs and newlines", "<svg " + ns + " viewBox=\"0\t0\n32  32\"/>", ""},
		{"zero viewBox", `<svg ` + ns + ` viewBox="0 0 0 0"/>`, "size"},
		{"zero width and height", `<svg ` + ns + ` width="0" height="0"/>`, "size"},
		{"xml stylesheet", `<?xml-stylesheet href="https://example.com/a.css"?><svg ` + ns + ` viewBox="0 0 1 1"/>`, "stylesheet"},
		{"external doctype", `<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd"><svg ` + ns + ` viewBox="0 0 1 1"/>`, "DOCTYPE"},
		{"system doctype", `<!DOCTYPE svg SYSTEM "x.dtd"><svg ` + ns + ` viewBox="0 0 1 1"/>`, "DOCTYPE"},
		{"plain doctype", `<!DOCTYPE svg><svg ` + ns + ` viewBox="0 0 1 1"/>`, ""},
		{"style import", `<svg ` + ns + ` viewBox="0 0 1 1"><style>@import "https://example.com/a.css";</style></svg>`, "@import"},
		{"style url", `<svg ` + ns + ` viewBox="0 0 1 1"><style>rect { fill: url(https://example.com/p.svg#g) }</style></svg>`, "url("},
		{"style url fragment", `<svg ` + ns + ` viewBox="0 0 1 1"><style>rect { fill: url( #g) }</style></svg>`, ""},
		{"style cdata url", `<svg ` + ns + ` viewBox="0 0 1 1"><style><![CDATA[rect { fill: URL('x.png') }]]></style></svg>`, "url("},
		{"style attribute url", `<svg ` + ns + ` viewBox="0 0 1 1"><rect style="fill: url(x.png)"/></svg>`, "url("},
		{"style attribute fragment", `<svg ` + ns + ` viewBox="0 0 1 1"><rect style="fill: url('#g')"/></svg>`, ""},
		{"escaped url in style", `<svg ` + ns + ` viewBox="0 0 1 1"><style>rect { fill: u\72 l(https://example.com/p.svg#g) }</style></svg>`, "url("},
		{"escaped char in url", `<svg ` + ns + ` viewBox="0 0 1 1"><rect style="fill: u\rl(x.png)"/></svg>`, "url("},
		{"escaped import", `<svg ` + ns + ` viewBox="0 0 1 1"><style>\40import "https://example.com/a.css";</style></svg>`, "@import"},
		{"fill attribute url", `<svg ` + ns + ` viewBox="0 0 1 1"><rect fill="url(https://example.com/p.svg#g)"/></svg>`, "url("},
		{"filter attribute url", `<svg ` + ns + ` viewBox="0 0 1 1"><rect filter="URL('x.svg#f')"/></svg>`, "url("},
		{"marker attribute escaped url", `<svg ` + ns + ` viewBox="0 0 1 1"><path marker-end="u\rl(x.svg#m)"/></svg>`, "url("},
		{"mask attribute fragment", `<svg ` + ns + ` viewBox="0 0 1 1"><rect mask="url(#m)" clip-path="url( '#c' )"/></svg>`, ""},
		{"url split by cdata", `<svg ` + ns + ` viewBox="0 0 1 1"><style>rect{fill:u<![CDATA[rl(https://example.com/p.svg#g)]]>}</style></svg>`, "url("},
		{"style url before a child element", `<svg ` + ns + ` viewBox="0 0 1 1"><style>rect{fill:url(x.png)}<g/></style></svg>`, "url("},
		{"foreignObject", `<svg ` + ns + ` viewBox="0 0 1 1"><foreignObject width="1" height="1"/></svg>`, "foreignObject"},
		{"iframe srcdoc", `<svg ` + ns + ` viewBox="0 0 1 1"><iframe xmlns="http://www.w3.org/1999/xhtml" srcdoc="x"/></svg>`, "iframe"},
		{"object data", `<svg ` + ns + ` viewBox="0 0 1 1"><object data="x.html"/></svg>`, "object"},
		{"embed", `<svg ` + ns + ` viewBox="0 0 1 1"><embed src="#x"/></svg>`, "embed"},
		{"set href to javascript", `<svg ` + ns + ` viewBox="0 0 1 1"><a><set attributeName="href" to="javascript:alert(1)"/></a></svg>`, "external reference"},
		{"animate xlink href values", `<svg ` + ns + ` viewBox="0 0 1 1"><a><animate attributeName="xlink:href" values="#a;https://example.com/"/></a></svg>`, "external reference"},
		{"animate href from by", `<svg ` + ns + ` viewBox="0 0 1 1"><a><animate attributeName="href" from="#a" by="x.svg"/></a></svg>`, "external reference"},
		{"set href to fragment", `<svg ` + ns + ` viewBox="0 0 1 1"><a><set attributeName="href" to="#b"/><animate attributeName="href" values="#a; #b"/></a></svg>`, ""},
		{"set fill to url is checked as an attribute", `<svg ` + ns + ` viewBox="0 0 1 1"><set attributeName="fill" to="red"/></svg>`, ""},
		{"image-set string", `<svg ` + ns + ` viewBox="0 0 1 1"><style>rect { fill: image-set("https://example.com/a.png" 1x) }</style></svg>`, "external"},
		{"image-set attribute", `<svg ` + ns + ` viewBox="0 0 1 1"><rect style="fill: -webkit-image-set('a.png' 1x, url(#g) 2x)"/></svg>`, "external"},
		{"image-set fragment", `<svg ` + ns + ` viewBox="0 0 1 1"><rect style="fill: image-set('#g' 1x, url(#h) 2x)"/></svg>`, ""},
		{"style css after a child element", `<svg ` + ns + ` viewBox="0 0 1 1"><style><x/>@import url(https://e.com/a.css);</style></svg>`, "@import"},
		{"text mentioning url", `<svg ` + ns + ` viewBox="0 0 1 1"><text>url(x)</text></svg>`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkSVG([]byte(tt.svg))
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("got %v, want %q", err, tt.want)
			}
		})
	}
}

func TestPNGNotDecodable(t *testing.T) {
	if err := checkPNG([]byte("nope")); err == nil {
		t.Error("garbage accepted as PNG")
	}
}

func encodePNG(t *testing.T, side int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 7)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPNGWithDamagedPixelDataIsRefused(t *testing.T) {
	data := encodePNG(t, 16)
	if err := checkPNG(data); err != nil {
		t.Fatalf("a whole PNG: %v", err)
	}
	if err := checkPNG(data[:len(data)/2]); err == nil {
		t.Error("a PNG cut short after its header was accepted")
	}
}

func TestPNGLargerThanTheSideLimitIsRefused(t *testing.T) {
	if err := checkPNG(encodePNG(t, maxPNGSide+1)); err == nil || !strings.Contains(err.Error(), "pixels") {
		t.Errorf("got %v", err)
	}
}

func TestDecodeCSSEscapes(t *testing.T) {
	tests := []struct{ in, want string }{
		{`plain`, `plain`},
		{`u\72 l`, `url`},
		{"u\\72\r\nl", `url`},
		{"u\\72\tl", `url`},
		{`\000075rl`, `url`},
		{`\0000751`, "u1"},
		{`\0 x`, "�x"},
		{`\110000`, "�"},
		{`\@import`, `@import`},
		{"a\\\nb", `ab`},
		{`end\`, `end\`},
	}
	for _, tt := range tests {
		if got := decodeCSSEscapes(tt.in); got != tt.want {
			t.Errorf("decodeCSSEscapes(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
