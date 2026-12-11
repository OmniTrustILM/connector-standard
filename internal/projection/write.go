package projection

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

const indentStep = 2

// WriteCapabilities replaces spec.capabilities in the descriptor at path with c.
// The YAML tree only locates the block; the new block is spliced into the
// original text so every other line, comment and key order stays as it was.
// A descriptor that is a symlink or not a regular file is refused.
func WriteCapabilities(path string, c descriptor.Capabilities) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file, not a symlink or a directory", path)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	updated, err := spliceCapabilities(original, c)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return writeAtomic(path, updated, info.Mode().Perm())
}

func spliceCapabilities(src []byte, c descriptor.Capabilities) ([]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(src, &root); err != nil {
		return nil, err
	}
	spec := mappingValue(&root, "spec")
	if spec == nil || len(spec.Content) < 2 {
		return nil, errors.New("no spec block with keys")
	}
	if root.Content[0].Style&yaml.FlowStyle != 0 || spec.Style&yaml.FlowStyle != 0 {
		return nil, errors.New("spec and the document around it must be in block style to write capabilities; convert the flow-style mapping to block style")
	}
	body, err := encodeCapabilities(c)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(src), "\n")
	key, value := mappingEntry(spec, "capabilities")
	if key == nil {
		first := spec.Content[0]
		at := first.Line - 1 - commentLines(first)
		block := capabilitiesBlock(first.Column-1, "", body)
		return verified(src, splice(lines, at, at, block), c)
	}
	indent := key.Column - 1
	keyLine := key.Line - 1
	header := ""
	if body != nil && valueOnNextLines(key, value) {
		header = lines[keyLine]
	}
	valueEnd, ok := flowEnd(lines, value)
	if !ok {
		return nil, errors.New("cannot find where the flow-style capabilities end; convert them to block style")
	}
	end := max(blockEnd(lines, keyLine+1, indent), valueEnd)
	block := capabilitiesBlock(indent, header, body)
	if header == "" && body != nil {
		block[0] = appendComment(block[0], key, value)
	}
	return verified(src, splice(lines, keyLine, end, block), c)
}

// verified joins the lines and checks that the result still holds exactly the
// capabilities that were meant to be written, and that everything outside
// spec.capabilities is as it was in src.
func verified(src []byte, lines []string, c descriptor.Capabilities) ([]byte, error) {
	out := []byte(strings.Join(lines, "\n"))
	var doc struct {
		Spec struct {
			Capabilities descriptor.Capabilities `yaml:"capabilities"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("result does not parse: %w", err)
	}
	if !reflect.DeepEqual(Normalize(doc.Spec.Capabilities), Normalize(c)) {
		return nil, errors.New("result does not hold the written capabilities")
	}
	before, err := withoutCapabilities(src)
	if err != nil {
		return nil, err
	}
	after, err := withoutCapabilities(out)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(before, after) {
		return nil, errors.New("result changes fields outside spec.capabilities")
	}
	return out, nil
}

// withoutCapabilities returns the document in src without spec.capabilities.
func withoutCapabilities(src []byte) (map[string]any, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, err
	}
	if spec, ok := doc["spec"].(map[string]any); ok {
		delete(spec, "capabilities")
	}
	return doc, nil
}

// valueOnNextLines reports whether the value of the key is a block that starts
// on the lines after the key, or is left out, so the key line can take a block.
// An explicit null such as "null" or "~" is a value on the key line.
func valueOnNextLines(key, value *yaml.Node) bool {
	if value.Kind == yaml.ScalarNode && value.Tag == "!!null" && value.Value == "" {
		return true
	}
	return value.Line > key.Line && value.Style&yaml.FlowStyle == 0 && value.Kind != yaml.ScalarNode
}

func appendComment(line string, key, value *yaml.Node) string {
	for _, c := range []string{key.LineComment, value.LineComment} {
		if c != "" {
			return line + " " + c
		}
	}
	return line
}

// capabilitiesBlock returns the lines of the capabilities key and its value.
// keyLine is the existing key line to keep, or empty to write a fresh one.
func capabilitiesBlock(indent int, keyLine string, body []string) []string {
	pad := strings.Repeat(" ", indent)
	if body == nil {
		return []string{pad + "capabilities: {}"}
	}
	if keyLine == "" {
		keyLine = pad + "capabilities:"
	}
	block := []string{keyLine}
	for _, l := range body {
		block = append(block, pad+strings.Repeat(" ", indentStep)+l)
	}
	return block
}

// encodeCapabilities returns the YAML lines of the normalized capabilities, or
// nil when there are none.
func encodeCapabilities(c descriptor.Capabilities) ([]string, error) {
	n := Normalize(c)
	if n.V1 == nil && n.V2 == nil {
		return nil, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(indentStep)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(buf.String(), "\n"), "\n"), nil
}

// blockEnd returns the index after the last line of the value that starts at
// from: lines are part of it until the first non-blank line that is not
// indented deeper than the key. Trailing blank lines are not part of it.
func blockEnd(lines []string, from, keyIndent int) int {
	end := from
	for i := from; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if leadingSpaces(lines[i]) <= keyIndent {
			break
		}
		end = i + 1
	}
	return end
}

// flowEnd returns the index after the line that closes a flow mapping or
// sequence value, which may sit at the key's indentation, or 0 for any other
// value. Brackets inside quoted scalars and comments are not counted. It
// reports false when the closing bracket is not found.
func flowEnd(lines []string, value *yaml.Node) (int, bool) {
	if value.Style&yaml.FlowStyle == 0 || (value.Kind != yaml.MappingNode && value.Kind != yaml.SequenceNode) {
		return 0, true
	}
	var s flowScanner
	for i := value.Line - 1; i < len(lines); i++ {
		from := 0
		if i == value.Line-1 {
			from = value.Column - 1
		}
		if s.closes(lines[i], from) {
			return i + 1, true
		}
	}
	return 0, false
}

// flowScanner tracks the bracket depth and open quote of a flow value across
// lines, and the last byte outside quotes and spaces.
type flowScanner struct {
	depth int
	quote byte
	prev  byte
}

// closes scans line from the byte at from and reports whether it closes the
// outermost bracket. A quote opens a quoted scalar only where a scalar starts;
// inside a plain scalar it is an ordinary character.
func (s *flowScanner) closes(line string, from int) bool {
	for j := from; j < len(line); j++ {
		c := line[j]
		if s.quote != 0 {
			j = s.skipQuoted(line, j)
			continue
		}
		switch {
		case c == ' ' || c == '\t':
			continue
		case (c == '"' || c == '\'') && strings.IndexByte("[{,:", s.prev) >= 0:
			s.quote = c
		case c == '#' && j > 0 && (line[j-1] == ' ' || line[j-1] == '\t'):
			return false
		case c == '{' || c == '[':
			s.depth++
		case c == '}' || c == ']':
			s.depth--
			if s.depth == 0 {
				return true
			}
		}
		s.prev = c
	}
	return false
}

// skipQuoted handles the byte at j inside a quoted scalar and returns the index
// of the last byte it consumed.
func (s *flowScanner) skipQuoted(line string, j int) int {
	c := line[j]
	doubled := j+1 < len(line) && line[j+1] == '\''
	switch {
	case c == '\\' && s.quote == '"':
		return j + 1
	case c == '\'' && s.quote == '\'' && doubled:
		return j + 1
	case c == s.quote:
		s.quote = 0
	}
	return j
}

func leadingSpaces(s string) int {
	return len(s) - len(strings.TrimLeft(s, " "))
}

func commentLines(n *yaml.Node) int {
	if n.HeadComment == "" {
		return 0
	}
	return len(strings.Split(n.HeadComment, "\n"))
}

// splice returns lines with lines[from:to] replaced by block.
func splice(lines []string, from, to int, block []string) []string {
	out := append([]string{}, lines[:from]...)
	out = append(out, block...)
	return append(out, lines[to:]...)
}

func mappingValue(root *yaml.Node, key string) *yaml.Node {
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return nil
	}
	_, v := mappingEntry(root.Content[0], key)
	return v
}

func mappingEntry(m *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".connector-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
