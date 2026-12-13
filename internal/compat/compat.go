// Package compat evaluates the version ranges used in connector descriptors.
package compat

import (
	"errors"
	"fmt"
	"math"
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

// ParseRange reports whether expr is a non-empty range in the Masterminds
// grammar.
func ParseRange(expr string) error {
	_, err := parse(expr)
	return err
}

// CheckRange is ParseRange for a range that names at most 32 versions and
// that at least one version satisfies, a pre-release only when expr names one.
func CheckRange(expr string) error {
	return checkRange(expr, false)
}

// CheckAffectedRange is CheckRange for a range that pre-releases always
// satisfy when their version is in it, as an advisory's affects.
func CheckAffectedRange(expr string) error {
	return checkRange(expr, true)
}

func parse(expr string) (*semver.Constraints, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, errors.New("version range is empty")
	}
	c, err := semver.NewConstraint(expr)
	if err != nil {
		return nil, fmt.Errorf("version range %q: %w", expr, err)
	}
	return c, nil
}

func checkRange(expr string, includePrerelease bool) error {
	if len(mentioned.FindAllStringIndex(expr, maxVersions+1)) > maxVersions {
		return fmt.Errorf("version range %q names more than %d versions", expr, maxVersions)
	}
	c, err := parse(expr)
	if err != nil {
		return err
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
		out = append(out, successors(v)...)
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

// successors returns the next patch, minor and major release of v that are
// representable: a component at its largest value has no successor.
func successors(v *semver.Version) []*semver.Version {
	var out []*semver.Version
	for _, s := range []struct {
		component uint64
		next      func() semver.Version
	}{{v.Patch(), v.IncPatch}, {v.Minor(), v.IncMinor}, {v.Major(), v.IncMajor}} {
		if s.component < math.MaxUint64 {
			next := s.next()
			out = append(out, &next)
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
