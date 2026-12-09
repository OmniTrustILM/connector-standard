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
