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
	for _, id := range []string{"acme-ca-connector", "null", strings.Repeat("a", 53)} {
		dir := initRepo(t, id)
		code, out, errOut := runCmd(t, "check", dir)
		requireOnlyPlaceholderWarnings(t, code, out, errOut)
	}
}
