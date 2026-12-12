// Package compat evaluates the version ranges used in connector descriptors.
package compat

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
)

var bound = regexp.MustCompile(`(>=|=>|<=|=<|>|<)\s*v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)`)

// ParseRange reports whether expr is a valid semantic version range that at
// least one version satisfies.
func ParseRange(expr string) error {
	if strings.TrimSpace(expr) == "" {
		return errors.New("version range is empty")
	}
	if _, err := semver.NewConstraint(expr); err != nil {
		return fmt.Errorf("version range %q: %w", expr, err)
	}
	for _, alternative := range strings.Split(expr, "||") {
		if !excludesAll(alternative) {
			return nil
		}
	}
	return fmt.Errorf("version range %q: no version satisfies it", expr)
}

type limit struct {
	version *semver.Version
	strict  bool
}

// excludesAll reports whether the lower and upper bounds that alternative
// gives with full versions leave no version between them.
func excludesAll(alternative string) bool {
	var lower, upper *limit
	for _, m := range bound.FindAllStringSubmatch(alternative, -1) {
		v, err := semver.NewVersion(m[2])
		if err != nil {
			continue
		}
		l := &limit{version: v, strict: !strings.Contains(m[1], "=")}
		if strings.Contains(m[1], ">") {
			lower = tighter(lower, l, 1)
		} else {
			upper = tighter(upper, l, -1)
		}
	}
	if lower == nil || upper == nil {
		return false
	}
	c := lower.version.Compare(upper.version)
	return c > 0 || c == 0 && (lower.strict || upper.strict)
}

// tighter returns the tighter of two limits: the higher lower limit for
// direction 1, the lower upper limit for direction -1.
func tighter(current, l *limit, direction int) *limit {
	if current == nil {
		return l
	}
	c := l.version.Compare(current.version) * direction
	if c > 0 || c == 0 && l.strict {
		return l
	}
	return current
}
