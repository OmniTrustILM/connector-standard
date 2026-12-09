// Package compat evaluates the version ranges used in connector descriptors.
package compat

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// ParseRange reports whether expr is a valid semantic version range.
func ParseRange(expr string) error {
	if strings.TrimSpace(expr) == "" {
		return errors.New("version range is empty")
	}
	if _, err := semver.NewConstraint(expr); err != nil {
		return fmt.Errorf("version range %q: %w", expr, err)
	}
	return nil
}

// Satisfies reports whether version lies within the range expr. A pre-release
// build is compared by its release version, so 2.21.0-rc.1 counts as 2.21.0.
func Satisfies(expr, version string) (bool, error) {
	constraint, err := semver.NewConstraint(expr)
	if err != nil {
		return false, fmt.Errorf("version range %q: %w", expr, err)
	}
	v, err := semver.NewVersion(version)
	if err != nil {
		return false, fmt.Errorf("version %q: %w", version, err)
	}
	release, err := v.SetPrerelease("")
	if err != nil {
		return false, err
	}
	release, err = release.SetMetadata("")
	if err != nil {
		return false, err
	}
	return constraint.Check(&release), nil
}
