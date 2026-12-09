package projection

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

const indentStep = 2

// WriteCapabilities replaces spec.capabilities in the descriptor at path with c.
// The YAML tree only locates the block; the new block is spliced into the
// original text so every other line, comment and key order stays as it was.
func WriteCapabilities(path string, c descriptor.Capabilities) error {
	original, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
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
		return verified(splice(lines, at, at, block), c)
	}
	indent := key.Column - 1
	keyLine := key.Line - 1
	header := ""
	if body != nil && valueOnNextLines(key, value) {
		header = lines[keyLine]
	}
	end := max(blockEnd(lines, keyLine+1, indent), flowEnd(lines, value))
	block := capabilitiesBlock(indent, header, body)
	if header == "" && body != nil {
		block[0] = appendComment(block[0], key, value)
	}
	return verified(splice(lines, keyLine, end, block), c)
}

// verified joins the lines and checks that the result still holds exactly the
// capabilities that were meant to be written.
func verified(lines []string, c descriptor.Capabilities) ([]byte, error) {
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
	return out, nil
}

// valueOnNextLines reports whether the value of the key is a block that starts
// on the lines after the key, or is empty.
func valueOnNextLines(key, value *yaml.Node) bool {
	if value.Kind == yaml.ScalarNode && value.Tag == "!!null" {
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
// value. Brackets inside quoted scalars and comments are not counted.
func flowEnd(lines []string, value *yaml.Node) int {
	if value.Style&yaml.FlowStyle == 0 || (value.Kind != yaml.MappingNode && value.Kind != yaml.SequenceNode) {
		return 0
	}
	var s flowScanner
	for i := value.Line - 1; i < len(lines); i++ {
		from := 0
		if i == value.Line-1 {
			from = value.Column - 1
		}
		if s.closes(lines[i], from) {
			return i + 1
		}
	}
	return len(lines)
}

// flowScanner tracks the bracket depth and open quote of a flow value across lines.
type flowScanner struct {
	depth int
	quote byte
}

// closes scans line from the byte at from and reports whether it closes the
// outermost bracket.
func (s *flowScanner) closes(line string, from int) bool {
	for j := from; j < len(line); j++ {
		c := line[j]
		switch {
		case s.quote != 0:
			j = s.skipQuoted(line, j)
		case c == '"' || c == '\'':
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
	}
	return false
}

// skipQuoted handles the byte at j inside a quoted scalar and returns the index
// of the last byte it consumed.
func (s *flowScanner) skipQuoted(line string, j int) int {
	switch line[j] {
	case '\\':
		if s.quote == '"' {
			return j + 1
		}
	case s.quote:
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
