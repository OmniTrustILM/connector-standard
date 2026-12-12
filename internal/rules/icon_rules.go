package rules

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxIconBytes is the largest icon the standard accepts, and maxPNGSide the
// largest width and height of a PNG icon, which bounds the memory decoding takes.
const (
	maxIconBytes = 65536
	maxPNGSide   = 2048
)

// iconErrorFormat reports an error reading or checking the icon file.
const iconErrorFormat = "icon: %v"

// cssSpace is the whitespace CSS allows around arguments.
const cssSpace = " \t\r\n\f"

func checkIcon(ctx *Context) []Finding {
	if ctx.Descriptor == nil || ctx.Descriptor.Metadata.Icon == "" {
		return nil
	}
	const path = "/metadata/icon"
	icon := ctx.Descriptor.Metadata.Icon
	fail := func(format string, args ...any) []Finding {
		return []Finding{errorAt("DESC-005", path, format, args...)}
	}

	ext := strings.ToLower(filepath.Ext(icon))
	if ext != ".svg" && ext != ".png" {
		return fail("icon %q must be an .svg or .png file", icon)
	}
	resolved, err := resolveInside(ctx.Dir, icon)
	if err != nil {
		return fail(iconErrorFormat, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return fail(iconErrorFormat, err)
	}
	if !info.Mode().IsRegular() {
		return fail("icon %q must be a regular file", icon)
	}
	if info.Size() > maxIconBytes {
		return fail("icon is %d bytes; at most %d are allowed", info.Size(), maxIconBytes)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return fail(iconErrorFormat, err)
	}

	if ext == ".png" {
		err = checkPNG(data)
	} else {
		err = checkSVG(data)
	}
	if err != nil {
		return fail(iconErrorFormat, err)
	}
	return nil
}

// CheckIconData checks the content of an icon of mediaType, image/png or
// image/svg+xml, as the icon rule checks an icon file. Data of any other media
// type is not checked.
func CheckIconData(mediaType string, data []byte) error {
	switch mediaType {
	case "image/png":
		return checkPNG(data)
	case "image/svg+xml":
		return checkSVG(data)
	}
	return nil
}

// checkPNG reads the size from the header and decodes the whole image only
// once the size is within maxPNGSide.
func checkPNG(data []byte) error {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("not a valid PNG: %w", err)
	}
	if cfg.Width != cfg.Height {
		return fmt.Errorf("must be square, is %dx%d", cfg.Width, cfg.Height)
	}
	if cfg.Width > maxPNGSide {
		return fmt.Errorf("is %dx%d pixels; at most %dx%d are allowed", cfg.Width, cfg.Height, maxPNGSide, maxPNGSide)
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		return fmt.Errorf("not a valid PNG: %w", err)
	}
	return nil
}

func checkSVG(data []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var scan svgScan
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("not a valid SVG: %w", err)
		}
		if err := scan.token(tok); err != nil {
			return err
		}
	}
	if scan.root == nil {
		return fmt.Errorf("not a valid SVG: no root element")
	}
	return checkSVGSquare(*scan.root)
}

// svgScan checks the tokens of an SVG one by one and keeps its root element
// and the text of the style element being read.
type svgScan struct {
	root  *xml.StartElement
	style styleText
}

func (s *svgScan) token(tok xml.Token) error {
	switch t := tok.(type) {
	case xml.Directive:
		return checkSVGDirective(t)
	case xml.ProcInst:
		if t.Target == "xml-stylesheet" {
			return fmt.Errorf("must not reference a stylesheet with xml-stylesheet")
		}
	case xml.CharData:
		if s.style.open {
			s.style.text.Write(t)
		}
	case xml.EndElement:
		return s.style.end()
	case xml.StartElement:
		s.style.start(t)
		if s.root == nil {
			if t.Name.Local != "svg" {
				return fmt.Errorf("the root element must be svg")
			}
			s.root = &t
		}
		return checkSVGElement(t)
	}
	return nil
}

// styleText collects the character data of a style element, CDATA sections
// and text around child elements included, so that the CSS is checked as one
// text when the style element ends.
type styleText struct {
	open  bool
	depth int // child elements open inside the style element
	text  strings.Builder
}

func (s *styleText) start(e xml.StartElement) {
	if s.open {
		s.depth++
		return
	}
	s.open = strings.EqualFold(e.Name.Local, "style")
}

// end handles an end element: it closes a child of the style element, or
// checks the collected CSS when the style element itself ends.
func (s *styleText) end() error {
	if !s.open {
		return nil
	}
	if s.depth > 0 {
		s.depth--
		return nil
	}
	s.open = false
	css := s.text.String()
	s.text.Reset()
	return checkCSS(css)
}

// checkSVGDirective refuses entity declarations and a DOCTYPE that names an
// external DTD.
func checkSVGDirective(d xml.Directive) error {
	upper := bytes.ToUpper(d)
	if bytes.Contains(upper, []byte("<!ENTITY")) {
		return fmt.Errorf("must not declare entities")
	}
	fields := bytes.Fields(upper)
	if len(fields) >= 3 && string(fields[0]) == "DOCTYPE" && (string(fields[2]) == "SYSTEM" || string(fields[2]) == "PUBLIC") {
		return fmt.Errorf("must not use a DOCTYPE with an external DTD")
	}
	return nil
}

// checkCSS refuses @import and url() that does not point at a # fragment.
func checkCSS(css string) error {
	lower := strings.ToLower(decodeCSSEscapes(css))
	if strings.Contains(lower, "@import") {
		return fmt.Errorf("must not use @import in a style")
	}
	if hasExternalURL(lower) {
		return fmt.Errorf("must not use url() with an external reference in a style")
	}
	return nil
}

// hasExternalURL reports whether the decoded, lower-case value holds a url(),
// or a string in image-set(), that does not point at a # fragment.
func hasExternalURL(lower string) bool {
	for rest := lower; ; {
		i := strings.Index(rest, "url(")
		if i < 0 {
			return hasExternalImageSet(lower)
		}
		rest = rest[i+len("url("):]
		if !strings.HasPrefix(strings.TrimLeft(rest, cssSpace+"'\""), "#") {
			return true
		}
	}
}

// hasExternalImageSet reports whether a string argument of an image-set() in
// the decoded, lower-case value does not point at a # fragment. Its url()
// arguments are left to hasExternalURL.
func hasExternalImageSet(lower string) bool {
	for rest := lower; ; {
		i := strings.Index(rest, "image-set(")
		if i < 0 {
			return false
		}
		rest = rest[i+len("image-set("):]
		args, _, _ := strings.Cut(rest, ")")
		for _, arg := range strings.Split(args, ",") {
			arg = strings.TrimLeft(arg, cssSpace)
			if arg != "" && (arg[0] == '"' || arg[0] == '\'') && !strings.HasPrefix(strings.TrimLeft(arg[1:], cssSpace), "#") {
				return true
			}
		}
	}
}

// decodeCSSEscapes replaces CSS escapes with the characters they stand for: a
// backslash and up to six hex digits, with one optional trailing whitespace, or
// a backslash and any other character. An escaped newline is dropped.
func decodeCSSEscapes(css string) string {
	if !strings.Contains(css, "\\") {
		return css
	}
	var b strings.Builder
	for i := 0; i < len(css); i++ {
		if css[i] != '\\' || i+1 == len(css) {
			b.WriteByte(css[i])
			continue
		}
		i = writeCSSEscape(&b, css, i+1)
	}
	return b.String()
}

// writeCSSEscape writes the character of the escape whose body starts at start,
// after the backslash, and returns the index of the escape's last byte.
func writeCSSEscape(b *strings.Builder, css string, start int) int {
	end := start
	for end < len(css) && end-start < 6 && isHexDigit(css[end]) {
		end++
	}
	if end == start {
		if css[start] != '\n' {
			b.WriteByte(css[start])
		}
		return start
	}
	r := utf8.RuneError
	if code, _ := strconv.ParseUint(css[start:end], 16, 32); code != 0 && code <= utf8.MaxRune && utf8.ValidRune(rune(code)) {
		r = rune(code)
	}
	b.WriteRune(r)
	switch {
	case strings.HasPrefix(css[end:], "\r\n"):
		return end + 1
	case end < len(css) && strings.IndexByte(" \t\n\r\f", css[end]) >= 0:
		return end
	}
	return end - 1
}

func isHexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// forbiddenElements carry scripts or other active content.
var forbiddenElements = map[string]bool{"script": true, "foreignobject": true, "iframe": true, "object": true, "embed": true}

// hrefAnimationValues are the attributes that give an animated attribute its values.
var hrefAnimationValues = map[string]bool{"to": true, "from": true, "by": true, "values": true}

func checkSVGElement(e xml.StartElement) error {
	if forbiddenElements[strings.ToLower(e.Name.Local)] {
		return fmt.Errorf("must not contain a %s element", e.Name.Local)
	}
	hrefAnimated := animatesHref(e)
	for _, a := range e.Attr {
		name := strings.ToLower(a.Name.Local)
		switch {
		case strings.HasPrefix(name, "on"):
			return fmt.Errorf("must not use the event attribute %s", a.Name.Local)
		case name == "style":
			if err := checkCSS(a.Value); err != nil {
				return err
			}
		case name == "href" || name == "src" || hrefAnimated && hrefAnimationValues[name]:
			if err := checkFragmentReferences(a); err != nil {
				return err
			}
		case hasExternalURL(strings.ToLower(decodeCSSEscapes(a.Value))):
			return fmt.Errorf("must not use url() with an external reference in %s", a.Name.Local)
		}
	}
	return nil
}

// animatesHref reports whether an animation element sets href or xlink:href.
func animatesHref(e xml.StartElement) bool {
	for _, a := range e.Attr {
		if a.Name.Local == "attributeName" {
			target := strings.ToLower(strings.TrimSpace(a.Value))
			return target == "href" || target == "xlink:href"
		}
	}
	return false
}

// checkFragmentReferences allows only # fragments in a reference attribute; a
// values list is checked entry by entry.
func checkFragmentReferences(a xml.Attr) error {
	refs := []string{a.Value}
	if strings.EqualFold(a.Name.Local, "values") {
		refs = strings.Split(a.Value, ";")
	}
	for _, ref := range refs {
		if !strings.HasPrefix(strings.TrimSpace(ref), "#") {
			return fmt.Errorf("must not use external reference %s=%q", a.Name.Local, a.Value)
		}
	}
	return nil
}

func checkSVGSquare(root xml.StartElement) error {
	attrs := map[string]string{}
	for _, a := range root.Attr {
		attrs[a.Name.Local] = a.Value
	}
	if vb, ok := attrs["viewBox"]; ok {
		fields := strings.FieldsFunc(vb, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
		if len(fields) != 4 {
			return fmt.Errorf("viewBox %q must hold four numbers", vb)
		}
		w, errW := strconv.ParseFloat(fields[2], 64)
		h, errH := strconv.ParseFloat(fields[3], 64)
		if errW != nil || errH != nil {
			return fmt.Errorf("viewBox %q must hold four numbers", vb)
		}
		return requireSquare(w, h)
	}
	w, errW := parseLength(attrs["width"])
	h, errH := parseLength(attrs["height"])
	if errW != nil || errH != nil {
		return fmt.Errorf("needs a viewBox, or a numeric width and height, to show it is square")
	}
	return requireSquare(w, h)
}

func parseLength(s string) (float64, error) {
	return strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "px"), 64)
}

func requireSquare(w, h float64) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("must have a positive size, is %gx%g", w, h)
	}
	if w != h {
		return fmt.Errorf("must be square, is %gx%g", w, h)
	}
	return nil
}
