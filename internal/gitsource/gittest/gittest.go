// Package gittest builds Git repositories for tests.
package gittest

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// CommitTime is the author and committer time of every commit Commit makes.
const CommitTime = "2026-01-02T03:04:05Z"

// Git runs git in dir and returns its trimmed output.
func Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return GitInput(t, dir, "", args...)
}

// GitInput runs git in dir with input on its standard input and returns its
// trimmed output.
func GitInput(t *testing.T, dir, input string, args ...string) string {
	t.Helper()
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("find git: %v", err)
	}
	cmd := exec.Command(bin, append([]string{"-C", dir}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Example", "GIT_AUTHOR_EMAIL=dev@example.com", "GIT_AUTHOR_DATE="+CommitTime,
		"GIT_COMMITTER_NAME=Example", "GIT_COMMITTER_EMAIL=dev@example.com", "GIT_COMMITTER_DATE="+CommitTime,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Init makes dir a repository with one commit of its files and returns the commit.
func Init(t *testing.T, dir string) string {
	t.Helper()
	Git(t, dir, "init", "--quiet", "-b", "main")
	return Commit(t, dir)
}

// Commit commits every file in dir and returns the commit.
func Commit(t *testing.T, dir string) string {
	t.Helper()
	Git(t, dir, "add", "--all")
	Git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "change")
	return Git(t, dir, "rev-parse", "HEAD")
}
