// Package rules holds the conformance rules for connector repositories.
package rules

import (
	"fmt"
	"slices"

	"github.com/Masterminds/semver/v3"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
)

// Earliest and Latest are the oldest and the newest rules versions.
const (
	Earliest = "1.0.0"
	Latest   = "1.0.0"
)

// Finding is one place where a repository breaks a rule; Path is a JSON pointer
// into the descriptor, or empty when the finding is not about a descriptor field.
type Finding struct {
	Rule     string
	Severity Severity
	Path     string
	Message  string
}

// Context is what the rules look at. Descriptor is nil when the descriptor does
// not pass the schema; rules that need typed fields then report nothing.
type Context struct {
	Dir        string
	Raw        []byte // nil when there is no connector.yaml; empty when the file is empty
	Descriptor *descriptor.Descriptor
	Rendered   []byte                   // helm template output; nil when the chart was not rendered
	Observed   *descriptor.Capabilities // nil without --url
	ObservedID string
}

// Rule is one check, introduced in rules version Since.
type Rule struct {
	ID      string
	Since   string
	Summary string
	Check   func(*Context) []Finding
}

const schemaRuleID = "DESC-001"

// All lists the rules in the order they run. The schema rule comes first.
func All() []Rule {
	return slices.Concat(descriptorRules(), layoutRules(), deployRules(), projectionRules())
}

// Run runs the rules introduced up to version. When the descriptor fails the
// schema, ctx.Descriptor is cleared so that rules needing typed fields skip it.
func Run(ctx *Context, version string) ([]Finding, error) {
	return runRules(All(), ctx, version)
}

// CheckVersion reports whether version is a semantic version from Earliest to Latest.
func CheckVersion(version string) error {
	_, err := parseVersion(version)
	return err
}

func parseVersion(version string) (*semver.Version, error) {
	target, err := semver.NewVersion(version)
	if err != nil {
		return nil, fmt.Errorf("rules version %q: %w", version, err)
	}
	if target.LessThan(semver.MustParse(Earliest)) || target.GreaterThan(semver.MustParse(Latest)) {
		return nil, fmt.Errorf("rules version %s is not supported: use a version from %s to %s", version, Earliest, Latest)
	}
	return target, nil
}

func runRules(all []Rule, ctx *Context, version string) ([]Finding, error) {
	target, err := parseVersion(version)
	if err != nil {
		return nil, err
	}
	if ctx.Descriptor == nil && len(ctx.Raw) > 0 {
		if d, err := descriptor.Parse(ctx.Raw); err == nil {
			ctx.Descriptor = d
		}
	}
	var findings []Finding
	for _, r := range all {
		since, err := semver.NewVersion(r.Since)
		if err != nil {
			return nil, fmt.Errorf("rule %s since %q: %w", r.ID, r.Since, err)
		}
		if since.GreaterThan(target) {
			continue
		}
		got := r.Check(ctx)
		findings = append(findings, got...)
		if r.ID == schemaRuleID && hasError(got) {
			ctx.Descriptor = nil
		}
	}
	return findings, nil
}

func hasError(findings []Finding) bool {
	for _, f := range findings {
		if f.Severity == Error {
			return true
		}
	}
	return false
}
