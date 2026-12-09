package rules

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"image"
	_ "image/png" // registers the PNG decoder for image.DecodeConfig
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// maxIconBytes is the largest icon the standard accepts.
const maxIconBytes = 65536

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
		return fail("icon: %v", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return fail("icon: %v", err)
	}
	if !info.Mode().IsRegular() {
		return fail("icon %q must be a regular file", icon)
	}
	if info.Size() > maxIconBytes {
		return fail("icon is %d bytes; at most %d are allowed", info.Size(), maxIconBytes)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return fail("icon: %v", err)
	}

	if ext == ".png" {
		err = checkPNG(data)
	} else {
		err = checkSVG(data)
	}
	if err != nil {
		return fail("icon: %v", err)
	}
	return nil
}

func checkPNG(data []byte) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("not a valid PNG: %w", err)
	}
	if cfg.Width != cfg.Height {
		return fmt.Errorf("must be square, is %dx%d", cfg.Width, cfg.Height)
	}
	return nil
}

func checkSVG(data []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var root *xml.StartElement
	inStyle := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("not a valid SVG: %w", err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			if err := checkSVGDirective(t); err != nil {
				return err
			}
		case xml.ProcInst:
			if t.Target == "xml-stylesheet" {
				return fmt.Errorf("must not reference a stylesheet with xml-stylesheet")
			}
		case xml.CharData:
			if inStyle {
				if err := checkCSS(string(t)); err != nil {
					return err
				}
			}
		case xml.EndElement:
			inStyle = false
		case xml.StartElement:
			inStyle = strings.EqualFold(t.Name.Local, "style")
			if root == nil {
				if t.Name.Local != "svg" {
					return fmt.Errorf("the root element must be svg")
				}
				root = &t
			}
			if err := checkSVGElement(t); err != nil {
				return err
			}
		}
	}
	if root == nil {
		return fmt.Errorf("not a valid SVG: no root element")
	}
	return checkSVGSquare(*root)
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
	lower := strings.ToLower(css)
	if strings.Contains(lower, "@import") {
		return fmt.Errorf("must not use @import in a style")
	}
	for rest := lower; ; {
		i := strings.Index(rest, "url(")
		if i < 0 {
			return nil
		}
		rest = rest[i+len("url("):]
		if !strings.HasPrefix(strings.TrimLeft(rest, " \t\r\n\f'\""), "#") {
			return fmt.Errorf("must not use url() with an external reference in a style")
		}
	}
}

func checkSVGElement(e xml.StartElement) error {
	if strings.EqualFold(e.Name.Local, "script") {
		return fmt.Errorf("must not contain a script element")
	}
	for _, a := range e.Attr {
		name := strings.ToLower(a.Name.Local)
		switch {
		case strings.HasPrefix(name, "on"):
			return fmt.Errorf("must not use the event attribute %s", a.Name.Local)
		case name == "style":
			if err := checkCSS(a.Value); err != nil {
				return err
			}
		case name == "href" || name == "src":
			if !strings.HasPrefix(strings.TrimSpace(a.Value), "#") {
				return fmt.Errorf("must not use external reference %s=%q", a.Name.Local, a.Value)
			}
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
