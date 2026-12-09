//go:build integration

package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestInitPassesCheckWithRendering(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	for _, id := range []string{"acme-ca-connector", "123", "null", strings.Repeat("a", 53)} {
		dir := initRepo(t, id)
		code, out, errOut := runCmd(t, "check", dir)
		if code != 0 || !strings.Contains(out, "0 errors, 0 warnings") {
			t.Errorf("%s: exit %d\nstdout: %s\nstderr: %s", id, code, out, errOut)
		}
	}
}
