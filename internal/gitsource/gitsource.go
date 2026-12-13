// Package gitsource reads a connector repository at a revision with the git binary,
// so any Git host works.
package gitsource

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Revision is the commit a ref names.
type Revision struct {
	Commit string
	Tag    string // the tag name when the ref names a tag
	Date   string // commit time, RFC 3339 in UTC
}

var (
	maxTreeEntries int64 = 10000
	maxTreeBytes   int64 = 256 << 20
)

const (
	quiet        = "--quiet"
	endOfOptions = "--end-of-options"
)

var gitPath = sync.OnceValues(func() (string, error) { return exec.LookPath("git") })

var urlCredentials = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/@\s]*@`)

// redact removes the user information of every URL in s.
func redact(s string) string {
	return urlCredentials.ReplaceAllString(s, "${1}")
}

// Clone clones the repository at source into dir as a bare repository.
func Clone(ctx context.Context, source, dir string) error {
	if _, err := git(ctx, "", "clone", quiet, "--bare", "--", source, dir); err != nil {
		return fmt.Errorf("clone %s: %w", redact(source), err)
	}
	return nil
}

// Resolve returns the commit ref names in repo, the tag when ref is a tag, and
// the commit time.
func Resolve(ctx context.Context, repo, ref string) (Revision, error) {
	commit, found, err := verifyCommit(ctx, repo, ref)
	if err != nil {
		return Revision{}, fmt.Errorf("resolve ref %q: %w", ref, err)
	}
	if !found {
		return Revision{}, fmt.Errorf("ref %q does not name a commit", ref)
	}
	rev := Revision{Commit: commit}
	tag := strings.TrimPrefix(ref, "refs/tags/")
	_, isTag, err := verifyCommit(ctx, repo, "refs/tags/"+tag)
	if err != nil {
		return Revision{}, fmt.Errorf("resolve ref %q: %w", ref, err)
	}
	if isTag {
		rev.Tag = tag
	}
	out, err := git(ctx, repo, "cat-file", "commit", rev.Commit)
	if err != nil {
		return Revision{}, err
	}
	if rev.Date, err = commitTime(out); err != nil {
		return Revision{}, fmt.Errorf("commit time of %s: %w", rev.Commit, err)
	}
	return rev, nil
}

// verifyCommit returns the commit name names in repo. found is false when git
// reports, with exit status 1, that name does not name a commit.
func verifyCommit(ctx context.Context, repo, name string) (commit string, found bool, err error) {
	out, err := git(ctx, repo, "rev-parse", "--verify", quiet, endOfOptions, name+"^{commit}")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(string(out)), true, nil
}

// commitTime returns the committer time of a raw commit object in RFC 3339, in UTC.
func commitTime(commit []byte) (string, error) {
	header, _, _ := bytes.Cut(commit, []byte("\n\n"))
	for line := range strings.SplitSeq(string(header), "\n") {
		rest, ok := strings.CutPrefix(line, "committer ")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 2 {
			break
		}
		seconds, err := strconv.ParseInt(fields[len(fields)-2], 10, 64)
		if err != nil {
			return "", err
		}
		return time.Unix(seconds, 0).UTC().Format(time.RFC3339), nil
	}
	return "", errors.New("the commit has no committer line")
}

type entry struct {
	mode, oid, path string
}

// Extract writes the tree of commit in repo into dst from its Git objects, with
// no attributes or filters applied. Symbolic links that stay inside the tree
// are kept as links; readers must resolve paths inside dst.
func Extract(ctx context.Context, repo, commit, dst string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := command(ctx, repo, "ls-tree", "-r", "-z", "--full-tree", endOfOptions, commit)
	entries, err := stream(cmd, cancel, readEntries)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer root.Close()
	var oids strings.Builder
	for _, e := range entries {
		oids.WriteString(e.oid + "\n")
	}
	cmd = command(ctx, repo, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(oids.String())
	_, err = stream(cmd, cancel, func(r *bufio.Reader) (struct{}, error) {
		return struct{}{}, writeEntries(r, root, entries)
	})
	if err != nil {
		return fmt.Errorf("read the objects of %s, which needs a full clone: %w", commit, err)
	}
	return nil
}

// stream runs cmd and hands its output to read. When read fails, cancel stops cmd.
func stream[T any](cmd *exec.Cmd, cancel context.CancelFunc, read func(*bufio.Reader) (T, error)) (T, error) {
	var zero T
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return zero, err
	}
	if err := cmd.Start(); err != nil {
		return zero, err
	}
	v, readErr := read(bufio.NewReader(out))
	if readErr != nil {
		cancel()
		_ = cmd.Wait()
		return zero, readErr
	}
	if err := cmd.Wait(); err != nil {
		return zero, gitError(err, &stderr)
	}
	return v, nil
}

// readEntries reads ls-tree -r -z output. Submodules are left out.
func readEntries(r *bufio.Reader) ([]entry, error) {
	var entries []entry
	seen := map[string]string{}
	for {
		line, err := r.ReadString(0)
		if errors.Is(err, io.EOF) && line == "" {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		meta, name, ok := strings.Cut(strings.TrimSuffix(line, "\x00"), "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			return nil, fmt.Errorf("unexpected tree entry %q", line)
		}
		if fields[1] != "blob" {
			continue
		}
		if int64(len(entries)) == maxTreeEntries {
			return nil, fmt.Errorf("the tree has more than %d entries", maxTreeEntries)
		}
		if err := claim(seen, name); err != nil {
			return nil, err
		}
		entries = append(entries, entry{mode: fields[0], oid: fields[2], path: name})
	}
}

// claim records name and its parent directories in seen, by their case-folded
// form, and refuses a name that leaves the tree or that would share a path with
// another entry on a case-insensitive file system.
func claim(seen map[string]string, name string) error {
	if !filepath.IsLocal(name) || path.Clean(name) != name {
		return fmt.Errorf("tree entry %q leaves the repository", name)
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		exact := strings.Join(parts[:i+1], "/")
		kind := exact + "/"
		if i == len(parts)-1 {
			kind = exact
		}
		key := cases.Fold().String(norm.NFC.String(exact))
		if prev, ok := seen[key]; ok && (prev != kind || kind == exact) {
			return fmt.Errorf("tree entry %q collides with %q on a case-insensitive file system", exact, strings.TrimSuffix(prev, "/"))
		}
		seen[key] = kind
	}
	return nil
}

// writeEntries reads cat-file --batch output for entries and writes each one
// into root.
func writeEntries(r *bufio.Reader, root *os.Root, entries []entry) error {
	var total int64
	links := map[string]string{}
	for _, e := range entries {
		header, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[0] != e.oid || fields[1] != "blob" {
			return fmt.Errorf("%s: unexpected object %q", e.path, strings.TrimSpace(header))
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return err
		}
		if total += size; total > maxTreeBytes {
			return fmt.Errorf("the tree has more than %d bytes", maxTreeBytes)
		}
		if err := writeEntry(root, e, r, size, links); err != nil {
			return fmt.Errorf("%s: %w", e.path, err)
		}
		if b, err := r.ReadByte(); err != nil || b != '\n' {
			return fmt.Errorf("%s: unexpected end of object", e.path)
		}
	}
	for link := range links {
		if err := resolveLink(link, links); err != nil {
			return fmt.Errorf("%s: %w", link, err)
		}
	}
	return nil
}

// maxLinkHops bounds the links followed while resolving one link.
const maxLinkHops = 40

// resolveLink follows link through the links of the tree, mapped from path to
// target, and fails when the chain leaves the tree or does not end.
func resolveLink(link string, links map[string]string) error {
	var dir []string
	if d := path.Dir(link); d != "." {
		dir = strings.Split(d, "/")
	}
	rest := strings.Split(links[link], "/")
	for hops := 0; len(rest) > 0; {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(dir) == 0 {
				return fmt.Errorf("the link to %q resolves outside the repository", links[link])
			}
			dir = dir[:len(dir)-1]
			continue
		}
		target, isLink := links[path.Join(append(dir, part)...)]
		if !isLink {
			dir = append(dir, part)
			continue
		}
		if hops++; hops > maxLinkHops {
			return fmt.Errorf("the link to %q goes through too many links", links[link])
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return nil
}

func writeEntry(root *os.Root, e entry, r io.Reader, size int64, links map[string]string) error {
	if err := root.MkdirAll(path.Dir(e.path), 0o755); err != nil {
		return err
	}
	if e.mode == "120000" {
		target := make([]byte, size)
		if _, err := io.ReadFull(r, target); err != nil {
			return err
		}
		if path.IsAbs(string(target)) {
			return fmt.Errorf("the link to %q points outside the repository", target)
		}
		links[e.path] = string(target)
		return root.Symlink(string(target), e.path)
	}
	perm := os.FileMode(0o644)
	if e.mode == "100755" {
		perm = 0o755
	}
	f, err := root.OpenFile(e.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(f, r, size); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Origin returns the https URL of the repository's origin remote.
func Origin(ctx context.Context, repo string) (string, error) {
	out, err := git(ctx, repo, "config", "--get", "remote.origin.url")
	if err != nil {
		return "", errors.New("the repository has no origin remote; give --repository")
	}
	return RepositoryURL(strings.TrimSpace(string(out)))
}

var scpLike = regexp.MustCompile(`^[A-Za-z0-9._-]+@([A-Za-z0-9.-]+):(.+)$`)

// RepositoryURL returns the https URL of a repository, without a trailing .git.
// SSH remotes become their https form; a URL that carries credentials is refused.
func RepositoryURL(raw string) (string, error) {
	if m := scpLike.FindStringSubmatch(raw); m != nil {
		raw = "https://" + m[1] + "/" + m[2]
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("the repository is not a URL")
	}
	if u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return "", errors.New("the repository is not a URL")
	}
	switch {
	case u.Scheme == "ssh":
		u.Scheme, u.User, u.Host = "https", nil, u.Hostname()
	case u.Scheme != "https":
		return "", fmt.Errorf("repository %q is not an https URL", redact(raw))
	case u.User != nil:
		return "", errors.New("the repository URL must not carry credentials")
	}
	u.RawQuery, u.Fragment = "", ""
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	return u.String(), nil
}

// command returns a git command for args. Reading a repository ignores
// inherited GIT_ variables, so that a variable such as GIT_DIR cannot redirect
// it, uses no system or user configuration, disables the repository settings
// that run programs, never fetches missing objects, and ignores replacement
// refs.
func command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	inherited := os.Environ()
	env := []string{"GIT_TERMINAL_PROMPT=0"}
	if dir != "" {
		inherited = slices.DeleteFunc(inherited, func(v string) bool { return strings.HasPrefix(v, "GIT_") })
		args = append([]string{"--no-replace-objects", "-C", dir, "-c", "safe.directory=*", "-c", "core.fsmonitor=false", "-c", "log.showSignature=false"}, args...)
		env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_LAZY_FETCH=1")
	}
	bin, err := gitPath()
	cmd := exec.CommandContext(ctx, bin, args...)
	if err != nil {
		cmd.Err = fmt.Errorf("find git: %w", err)
	}
	cmd.Env = append(inherited, env...)
	return cmd
}

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := command(ctx, dir, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, gitError(err, &stderr)
	}
	return out, nil
}

// gitError adds git's diagnostics, with URL credentials removed, to err.
func gitError(err error, stderr *bytes.Buffer) error {
	if msg := strings.TrimSpace(redact(stderr.String())); msg != "" {
		return fmt.Errorf("%w: %s", err, msg)
	}
	return err
}
