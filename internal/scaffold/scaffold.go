// Package scaffold writes the skeleton of a new connector repository.
package scaffold

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"unicode"

	"github.com/OmniTrustILM/connector-standard/internal/rules"
)

// The templates use [[ ]] so that the {{ }} of the Helm templates pass through.
//
//go:embed all:files
var files embed.FS

const (
	filesRoot   = "files"
	idToken     = "__ID__"
	tmplSuffix  = ".tmpl"
	leftDelim   = "[["
	rightDelim  = "]]"
	dirPerm     = 0o755
	filePerm    = 0o644
	createFlags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
)

// idPattern is a DNS-1123 label. It is stricter than metadata.id in the schema
// because the id names the chart, the container and other Kubernetes objects.
var idPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// maxIDLength is Helm's limit on release names: check renders the chart with
// the chart name, which is the id, as the release name.
const maxIDLength = 53

// Params are the values the skeleton is written with.
type Params struct {
	ID   string // metadata.id; also the chart, container and image name
	Name string // display name; the id when empty
}

// ConflictError lists the files that already exist; nothing was written.
type ConflictError struct {
	Paths []string
}

func (e *ConflictError) Error() string {
	return "these files already exist, nothing was written:\n  " + strings.Join(e.Paths, "\n  ")
}

// Write writes the skeleton into dir, creating it when needed, and returns the
// written paths relative to dir. It never overwrites a file: when any file it
// would write exists, it writes nothing and returns a *ConflictError. Every
// file is written through an os.Root on dir, so nothing is written outside it,
// and on a failure every file and directory it created is removed again.
func Write(dir string, p Params) ([]string, error) {
	if err := validate(&p); err != nil {
		return nil, err
	}
	rendered, err := render(p)
	if err != nil {
		return nil, err
	}
	paths := slices.Sorted(maps.Keys(rendered))

	createdDirs, err := makeDir(dir)
	if err != nil {
		return nil, err
	}
	err = writeRooted(dir, paths, rendered)
	if err != nil {
		return nil, errors.Join(err, removeDirs(createdDirs))
	}
	return paths, nil
}

func validate(p *Params) error {
	if len(p.ID) > maxIDLength || !idPattern.MatchString(p.ID) {
		return fmt.Errorf("id %q must be a DNS-1123 label (lower-case letters, digits and '-', starting and ending with a letter or digit) because it names the chart, the container and other Kubernetes objects, "+
			"and at most %d characters because Helm limits release names to that length", p.ID, maxIDLength)
	}
	if p.ID[0] < 'a' || p.ID[0] > 'z' {
		return fmt.Errorf("id %q must start with a lower-case letter because it names the chart's Service, and Kubernetes Service names must start with a letter", p.ID)
	}
	if p.Name == "" {
		p.Name = p.ID
	}
	if strings.ContainsFunc(p.Name, unicode.IsControl) {
		return fmt.Errorf("name %q must not contain control characters", p.Name)
	}
	return nil
}

// writeRooted checks for conflicts and writes the files below dir, removing
// what it created when a write fails.
func writeRooted(dir string, paths []string, rendered map[string][]byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := preflight(root, dir, paths); err != nil {
		return err
	}
	w := &rootWriter{root: root}
	for _, rel := range paths {
		if err := w.write(rel, rendered[rel]); err != nil {
			return errors.Join(err, w.rollback())
		}
	}
	return nil
}

// preflight fails when a file to write exists, or when the repository already
// holds a descriptor elsewhere: a repository holds one connector.
func preflight(root *os.Root, dir string, paths []string) error {
	var conflicts []string
	for _, rel := range paths {
		_, err := root.Lstat(filepath.FromSlash(rel))
		switch {
		case err == nil:
			conflicts = append(conflicts, rel)
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
	}
	if len(conflicts) > 0 {
		return &ConflictError{Paths: conflicts}
	}
	found, err := rules.FindDescriptors(dir)
	if err != nil {
		return err
	}
	if len(found) > 0 {
		return fmt.Errorf("the directory already holds %s, nothing was written: a repository holds one connector", strings.Join(found, ", "))
	}
	return nil
}

// rootWriter writes files below root and remembers what it created.
type rootWriter struct {
	root    *os.Root
	created []string // files and directories, in the order they were created
}

func (w *rootWriter) write(rel string, content []byte) error {
	if err := w.mkdirs(path.Dir(rel)); err != nil {
		return err
	}
	f, err := w.root.OpenFile(filepath.FromSlash(rel), createFlags, filePerm)
	if err != nil {
		return err
	}
	w.created = append(w.created, rel)
	_, err = f.Write(content)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (w *rootWriter) mkdirs(rel string) error {
	if rel == "." {
		return nil
	}
	if err := w.mkdirs(path.Dir(rel)); err != nil {
		return err
	}
	err := w.root.Mkdir(filepath.FromSlash(rel), dirPerm)
	if err == nil {
		w.created = append(w.created, rel)
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	return err
}

// rollback removes what the writer created and reports every path it could
// not remove.
func (w *rootWriter) rollback() error {
	var errs []error
	for _, rel := range slices.Backward(w.created) {
		if err := w.root.Remove(filepath.FromSlash(rel)); err != nil {
			errs = append(errs, fmt.Errorf("clean up %s: %w", rel, err))
		}
	}
	return errors.Join(errs...)
}

// makeDir creates dir and its missing parents, and returns the directories it
// created, outermost first.
func makeDir(dir string) ([]string, error) {
	var missing []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		_, err := os.Lstat(d)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		missing = append(missing, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	var created []string
	for _, d := range slices.Backward(missing) {
		if err := os.Mkdir(d, dirPerm); err != nil {
			return nil, errors.Join(err, removeDirs(created))
		}
		created = append(created, d)
	}
	return created, nil
}

// removeDirs removes dirs, innermost first, and reports every directory it
// could not remove.
func removeDirs(dirs []string) error {
	var errs []error
	for _, d := range slices.Backward(dirs) {
		if err := os.Remove(d); err != nil {
			errs = append(errs, fmt.Errorf("clean up %s: %w", d, err))
		}
	}
	return errors.Join(errs...)
}

// render returns the content of every file by its path relative to the repository.
func render(p Params) (map[string][]byte, error) {
	funcs := template.FuncMap{"quote": strconv.Quote}
	out := map[string][]byte{}
	err := fs.WalkDir(files, filesRoot, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := files.ReadFile(name)
		if err != nil {
			return err
		}
		t, err := template.New(path.Base(name)).Delims(leftDelim, rightDelim).Funcs(funcs).Parse(string(raw))
		if err != nil {
			return err
		}
		var buf bytes.Buffer
		if err := t.Execute(&buf, p); err != nil {
			return err
		}
		rel := strings.TrimSuffix(strings.TrimPrefix(name, filesRoot+"/"), tmplSuffix)
		out[strings.ReplaceAll(rel, idToken, p.ID)] = buf.Bytes()
		return nil
	})
	return out, err
}
