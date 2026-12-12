// Package compat evaluates the version ranges used in connector descriptors.
package compat

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
)

var (
	mentioned = regexp.MustCompile(`\d+(?:\.(?:\d+|[xX*]))?(?:\.(?:\d+|[xX*]))?(?:-[0-9A-Za-z.-]+)?`)
	wildcard  = regexp.MustCompile(`[xX*]`)
)

// maxVersions bounds the versions a range may mention, which keeps checking it
// cheap.
const maxVersions = 32

// ParseRange reports whether expr is a valid semantic version range that at
// least one version satisfies, a pre-release only when expr names one.
func ParseRange(expr string) error {
	return parseRange(expr, false)
}

// ParseAffectedRange is ParseRange for a range that pre-releases always
// satisfy when their version is in it, as an advisory's affects.
func ParseAffectedRange(expr string) error {
	return parseRange(expr, true)
}

func parseRange(expr string, includePrerelease bool) error {
	if strings.TrimSpace(expr) == "" {
		return errors.New("version range is empty")
	}
	if n := len(mentioned.FindAllStringIndex(expr, maxVersions+1)); n > maxVersions {
		return fmt.Errorf("version range %q names more than %d versions", expr, maxVersions)
	}
	c, err := semver.NewConstraint(expr)
	if err != nil {
		return fmt.Errorf("version range %q: %w", expr, err)
	}
	c.IncludePrerelease = includePrerelease
	for _, v := range candidates(expr) {
		if c.Check(v) {
			return nil
		}
	}
	return fmt.Errorf("version range %q: no version satisfies it", expr)
}

// candidates returns versions that include the lowest version satisfying any
// range built from the versions expr mentions: 0.0.0, and each mentioned
// version with its next patch, minor and major release and, for a
// pre-release, the next pre-release; and the lowest pre-release of each
// release among them.
func candidates(expr string) []*semver.Version {
	out := []*semver.Version{semver.New(0, 0, 0, "", "")}
	for _, m := range mentioned.FindAllString(expr, -1) {
		v, err := mentionedVersion(m)
		if err != nil {
			continue
		}
		out = append(out, v, semver.New(v.Major(), v.Minor(), v.Patch(), "", ""))
		for _, next := range []semver.Version{v.IncPatch(), v.IncMinor(), v.IncMajor()} {
			out = append(out, &next)
		}
		if v.Prerelease() != "" {
			if next, err := v.SetPrerelease(v.Prerelease() + ".0"); err == nil {
				out = append(out, &next)
			}
		}
	}
	for _, v := range out {
		if lowest, err := v.SetPrerelease("0"); err == nil && v.Prerelease() == "" {
			out = append(out, &lowest)
		}
	}
	return out
}

// mentionedVersion parses a version as a range mentions it, reading wildcard
// parts of its core as zero and keeping its pre-release.
func mentionedVersion(m string) (*semver.Version, error) {
	core, pre, found := strings.Cut(m, "-")
	core = wildcard.ReplaceAllString(core, "0")
	if found {
		core += "-" + pre
	}
	return semver.NewVersion(core)
}
