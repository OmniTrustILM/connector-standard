package gitsource

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/gitsource/gittest"
)

func fixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "overview.md"), []byte("# Overview\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("docs/overview.md", filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	return dir, gittest.Init(t, dir)
}

func TestResolve(t *testing.T) {
	ctx := context.Background()
	dir, commit := fixture(t)
	gittest.Git(t, dir, "tag", "v1.2.3")
	gittest.Git(t, dir, "tag", "-a", "-m", "annotated", "2.0.0")

	for _, tc := range []struct{ ref, tag string }{
		{"HEAD", ""},
		{"main", ""},
		{commit, ""},
		{commit[:12], ""},
		{"v1.2.3", "v1.2.3"},
		{"refs/tags/v1.2.3", "v1.2.3"},
		{"2.0.0", "2.0.0"},
	} {
		rev, err := Resolve(ctx, dir, tc.ref)
		if err != nil {
			t.Fatalf("%s: %v", tc.ref, err)
		}
		want := Revision{Commit: commit, Tag: tc.tag, Date: gittest.CommitTime}
		if rev != want {
			t.Errorf("%s: got %+v, want %+v", tc.ref, rev, want)
		}
	}
	if _, err := Resolve(ctx, dir, "no-such-ref"); err == nil || !strings.Contains(err.Error(), `ref "no-such-ref" does not name a commit`) {
		t.Errorf("unknown ref: %v", err)
	}
	_, err := Resolve(ctx, t.TempDir(), "v1.2.3")
	if err == nil || !strings.Contains(err.Error(), "v1.2.3") || strings.Contains(err.Error(), "does not name a commit") {
		t.Errorf("not a repository: %v", err)
	}
}

func TestCloneAndExtract(t *testing.T) {
	ctx := context.Background()
	src, commit := fixture(t)
	bare := filepath.Join(t.TempDir(), "repo.git")
	if err := Clone(ctx, src, bare); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := Extract(ctx, bare, commit, dst); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "link.md"))
	if err != nil || string(got) != "# Overview\n" {
		t.Errorf("link.md: %q %v", got, err)
	}
	if target, err := os.Readlink(filepath.Join(dst, "link.md")); err != nil || target != "docs/overview.md" {
		t.Errorf("link.md is not the link: %q %v", target, err)
	}
	if info, err := os.Stat(filepath.Join(dst, "run.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("run.sh is not executable: %v %v", info, err)
	}

	if err := Clone(ctx, filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "x")); err == nil {
		t.Error("cloning a missing repository passed")
	}
	if err := Extract(ctx, bare, strings.Repeat("0", 40), t.TempDir()); err == nil {
		t.Error("extracting a missing commit passed")
	}
}

type node struct{ mode, content string }

// craft returns a bare repository and a commit whose tree holds entries, each
// path mapped to its mode and content, written with plumbing so that it may
// hold what a work tree cannot.
func craft(t *testing.T, entries map[string]node) (string, string) {
	t.Helper()
	repo := t.TempDir()
	gittest.Git(t, repo, "init", "--quiet", "--bare")
	return repo, gittest.Git(t, repo, "commit-tree", "-m", "crafted", mktree(t, repo, entries))
}

func mktree(t *testing.T, repo string, entries map[string]node) string {
	t.Helper()
	subs := map[string]map[string]node{}
	var lines []string
	for p, n := range entries {
		if dir, rest, ok := strings.Cut(p, "/"); ok {
			if subs[dir] == nil {
				subs[dir] = map[string]node{}
			}
			subs[dir][rest] = n
			continue
		}
		if n.mode == "160000" {
			lines = append(lines, fmt.Sprintf("160000 commit %s\t%s", n.content, p))
			continue
		}
		oid := gittest.GitInput(t, repo, n.content, "hash-object", "-w", "--stdin")
		lines = append(lines, fmt.Sprintf("%s blob %s\t%s", n.mode, oid, p))
	}
	for dir, sub := range subs {
		lines = append(lines, fmt.Sprintf("040000 tree %s\t%s", mktree(t, repo, sub), dir))
	}
	return gittest.GitInput(t, repo, strings.Join(lines, "\n")+"\n", "mktree")
}

func TestExtractRefusesUnsafeTrees(t *testing.T) {
	ctx := context.Background()
	outside := t.TempDir()
	for name, tc := range map[string]struct {
		entries map[string]node
		want    string
	}{
		"link and directory differing in case": {map[string]node{"Docs": {"120000", outside}, "docs/x.md": {"100644", "x"}}, "collides"},
		"file and directory differing in case": {map[string]node{"a": {"100644", "x"}, "A/b": {"100644", "y"}}, "collides"},
		"files differing in case":              {map[string]node{"readme.md": {"100644", "x"}, "README.md": {"100644", "y"}}, "collides"},
		"absolute link":                        {map[string]node{"link": {"120000", outside}}, "outside the repository"},
		"link to the parent":                   {map[string]node{"docs/link": {"120000", "../../x"}}, "outside the repository"},
		"link out through another link":        {map[string]node{"top": {"120000", "."}, "sub/link": {"120000", "../top/../" + filepath.Base(outside)}}, "outside the repository"},
		"links in a loop":                      {map[string]node{"a": {"120000", "b"}, "b": {"120000", "a"}}, "too many links"},
	} {
		t.Run(name, func(t *testing.T) {
			repo, commit := craft(t, tc.entries)
			err := Extract(ctx, repo, commit, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
			if written, _ := os.ReadDir(outside); len(written) > 0 {
				t.Errorf("wrote outside the tree: %v", written)
			}
		})
	}
}

func TestExtractKeepsLinksInsideTheTree(t *testing.T) {
	repo, commit := craft(t, map[string]node{
		"docs/a.md":   {"100644", "a\n"},
		"docs/link":   {"120000", "a.md"},
		"up":          {"120000", "docs"},
		"sub/module":  {"160000", strings.Repeat("1", 40)},
		"docs/run.sh": {"100755", "#!/bin/sh\n"},
		"docs/sub/b":  {"100644", "b\n"},
		"deep":        {"120000", "docs/sub"},
		"back":        {"120000", "deep/../../docs/a.md"},
	})
	dst := t.TempDir()
	if err := Extract(context.Background(), repo, commit, dst); err != nil {
		t.Fatal(err)
	}
	for link, want := range map[string]string{"docs/link": "a.md", "up": "docs", "back": "deep/../../docs/a.md"} {
		if got, err := os.Readlink(filepath.Join(dst, link)); err != nil || got != want {
			t.Errorf("%s: %q %v", link, got, err)
		}
	}
	for _, link := range []string{"up/link", "back"} {
		if got, err := os.ReadFile(filepath.Join(dst, link)); err != nil || string(got) != "a\n" {
			t.Errorf("%s: %q %v", link, got, err)
		}
	}
}

func TestExtractWritesCommittedBytes(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		".gitattributes": "subst.txt export-subst\nignored.txt export-ignore\n",
		"subst.txt":      "$Format:%H$\n",
		"ignored.txt":    "kept\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := gittest.Init(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("* export-ignore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := Extract(context.Background(), dir, commit, dst); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"subst.txt": "$Format:%H$\n", "ignored.txt": "kept\n"} {
		if got, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(got) != want {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
}

func TestConfiguredProgramsDoNotRun(t *testing.T) {
	ctx := context.Background()
	dir, _ := fixture(t)
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "program.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	head := gittest.Git(t, dir, "cat-file", "commit", "HEAD")
	signed := strings.Replace(head, "\n\n", "\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n -----END PGP SIGNATURE-----\n\n", 1) + "\n"
	commit := gittest.GitInput(t, dir, signed, "hash-object", "-t", "commit", "-w", "--stdin")
	settings := "[log]\n\tshowSignature = true\n[gpg]\n\tprogram = " + script + "\n[core]\n\tfsmonitor = " + script + "\n"
	config, err := os.OpenFile(filepath.Join(dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.WriteString(settings); err != nil {
		t.Fatal(err)
	}
	config.Close()
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte(settings), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)

	rev, err := Resolve(ctx, dir, commit)
	if err != nil || rev.Date != gittest.CommitTime {
		t.Fatalf("got %+v %v", rev, err)
	}
	if err := Extract(ctx, dir, commit, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("git ran a program named in the configuration")
	}
}

func TestExtractBudget(t *testing.T) {
	ctx := context.Background()
	dir, commit := fixture(t)
	entries, size := maxTreeEntries, maxTreeBytes
	t.Cleanup(func() { maxTreeEntries, maxTreeBytes = entries, size })

	maxTreeEntries = 2
	if err := Extract(ctx, dir, commit, t.TempDir()); err == nil || !strings.Contains(err.Error(), "more than 2 entries") {
		t.Errorf("entries: %v", err)
	}
	maxTreeEntries, maxTreeBytes = entries, 20
	if err := Extract(ctx, dir, commit, t.TempDir()); err == nil || !strings.Contains(err.Error(), "more than 20 bytes") {
		t.Errorf("bytes: %v", err)
	}
}

func TestCloneErrorsHideCredentials(t *testing.T) {
	err := Clone(context.Background(), "https://user:s3cret@127.0.0.1:1/example/repo.git", filepath.Join(t.TempDir(), "x"))
	if err == nil || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "user:") {
		t.Errorf("got %v", err)
	}
}

func TestOrigin(t *testing.T) {
	ctx := context.Background()
	dir, _ := fixture(t)
	if _, err := Origin(ctx, dir); err == nil {
		t.Error("no origin passed")
	}
	gittest.Git(t, dir, "remote", "add", "origin", "git@git.example.com:example/example-authority-connector.git")
	got, err := Origin(ctx, dir)
	if err != nil || got != "https://git.example.com/example/example-authority-connector" {
		t.Errorf("got %q %v", got, err)
	}
}

func TestRepositoryURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://git.example.com/example/repo.git":      "https://git.example.com/example/repo",
		"https://git.example.com/example/repo/":         "https://git.example.com/example/repo",
		"git@git.example.com:example/repo.git":          "https://git.example.com/example/repo",
		"ssh://git@git.example.com:2222/example/repo":   "https://git.example.com/example/repo",
		"https://git.example.com:8443/example/repo?x#y": "https://git.example.com:8443/example/repo",
	} {
		got, err := RepositoryURL(in)
		if err != nil || got != want {
			t.Errorf("%s: got %q %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"http://git.example.com/example/repo", "https://user:token@git.example.com/example/repo", "https://git.example.com", "/local/path", "::"} {
		if got, err := RepositoryURL(in); err == nil {
			t.Errorf("%s: got %q", in, got)
		}
	}
}

func TestRepositoryURLErrorsHideCredentials(t *testing.T) {
	for _, in := range []string{
		"http://user:s3cret@git.example.com/example/repo",
		"https://user:s3cret@git.example.com",
		"https://user:s3cret@git.example.com:port/example/repo",
		"ssh-other://user:s3cret@git.example.com/example/repo",
	} {
		_, err := RepositoryURL(in)
		if err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: got %v", in, err)
		}
	}
}

func TestExtractIgnoresReplacementRefs(t *testing.T) {
	ctx := context.Background()
	dir, commit := fixture(t)
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\necho replaced\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	replacement := gittest.Commit(t, dir)
	gittest.Git(t, dir, "replace", commit, replacement)
	dst := t.TempDir()
	if err := Extract(ctx, dir, commit, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "run.sh")); err != nil || string(got) != "#!/bin/sh\n" {
		t.Errorf("run.sh: %q %v", got, err)
	}
}

func TestInheritedGitVariablesDoNotRedirectReads(t *testing.T) {
	ctx := context.Background()
	other, _ := fixture(t)
	gittest.Git(t, other, "remote", "add", "origin", "https://git.example.com/example/other")
	dir, _ := fixture(t)
	if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("extra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit := gittest.Commit(t, dir)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)

	rev, err := Resolve(ctx, dir, "HEAD")
	if err != nil || rev.Commit != commit {
		t.Errorf("resolved %+v %v, want %s", rev, err, commit)
	}
	if got, err := Origin(ctx, dir); err == nil {
		t.Errorf("read the origin %q of the other repository", got)
	}
}

func TestExtractDoesNotFetchMissingObjects(t *testing.T) {
	source, commit := fixture(t)
	gittest.Git(t, source, "config", "uploadpack.allowFilter", "true")
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Git(t, t.TempDir(), "clone", "--quiet", "--no-checkout", "--filter=blob:none", "file://"+source, clone)
	err := Extract(context.Background(), clone, commit, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "full clone") {
		t.Errorf("got %v", err)
	}
}
