package rules

import (
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/OmniTrustILM/connector-standard/internal/compat"
	"github.com/OmniTrustILM/connector-standard/internal/deploy"
	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

const (
	ruleDesc004          = "DESC-004"
	ruleDesc006          = "DESC-006"
	ruleDesc007          = "DESC-007"
	highAvailabilityPath = "/spec/sizing/replicas/highAvailability"
)

func descriptorRules() []Rule {
	return []Rule{
		{ID: schemaRuleID, Since: "1.0.0", Summary: "the descriptor validates against the connector schema", Check: checkSchema},
		{ID: "DESC-002", Since: "1.0.0", Summary: "compatibility ranges parse", Check: checkRangeSyntax},
		{ID: "DESC-003", Since: "1.0.0", Summary: "a deprecated or retired connector names its successor", Check: checkSuccessor},
		{ID: ruleDesc004, Since: "1.0.0", Summary: "a secret parameter binds to a Secret reference and has no default", Check: checkSecretBinding},
		{ID: "DESC-005", Since: "1.0.0", Summary: "the icon is a small, safe, square SVG or PNG inside the repository", Check: checkIcon},
		{ID: ruleDesc006, Since: "1.0.0", Summary: "sizing is consistent and readable by the calculator", Check: checkSizing},
		{ID: ruleDesc007, Since: "1.1.0", Summary: "some version satisfies each compatibility range, which names at most 32 versions", Check: checkRangeSatisfiable},
	}
}

func errorAt(rule, path, format string, args ...any) Finding {
	return Finding{Rule: rule, Severity: Error, Path: path, Message: fmt.Sprintf(format, args...)}
}

func warningAt(rule, path, format string, args ...any) Finding {
	return Finding{Rule: rule, Severity: Warning, Path: path, Message: fmt.Sprintf(format, args...)}
}

// checkSchema reports nothing when Raw is nil: a missing descriptor is LAYOUT-001's
// finding. A descriptor that passes the schema but does not decode into the typed
// fields is reported too, so the rules that need them are not skipped silently.
func checkSchema(ctx *Context) []Finding {
	if ctx.Raw == nil {
		return nil
	}
	if err := descriptor.CheckDocuments(ctx.Raw); err != nil {
		return []Finding{errorAt(schemaRuleID, "", "%v", err)}
	}
	violations, err := descriptor.ValidateSchema(ctx.Raw)
	if err != nil {
		return []Finding{errorAt(schemaRuleID, "", "%v", err)}
	}
	findings := make([]Finding, 0, len(violations))
	for _, v := range violations {
		findings = append(findings, errorAt(schemaRuleID, v.Path, "%s", v.Message))
	}
	if len(findings) == 0 {
		if _, err := descriptor.Parse(ctx.Raw); err != nil {
			return []Finding{errorAt(schemaRuleID, "", "%v", err)}
		}
	}
	return findings
}

func checkRangeSyntax(ctx *Context) []Finding {
	return rangeFindings(ctx, "DESC-002", compat.ParseRange)
}

// checkRangeSatisfiable leaves a range that does not parse to DESC-002.
func checkRangeSatisfiable(ctx *Context) []Finding {
	return rangeFindings(ctx, ruleDesc007, func(expr string) error {
		if compat.ParseRange(expr) != nil {
			return nil
		}
		return compat.CheckRange(expr)
	})
}

// rangeFindings reports, as rule, every compatibility range that is set and
// that check refuses.
func rangeFindings(ctx *Context, rule string, check func(string) error) []Finding {
	if ctx.Descriptor == nil {
		return nil
	}
	c := ctx.Descriptor.Spec.Compatibility
	var findings []Finding
	for _, r := range []struct{ field, expr string }{
		{"platform", c.Platform},
		{"operator", c.Operator},
		{"kubernetes", c.Kubernetes},
	} {
		if r.expr == "" {
			continue
		}
		if err := check(r.expr); err != nil {
			findings = append(findings, errorAt(rule, "/spec/compatibility/"+r.field, "%v", err))
		}
	}
	return findings
}

func checkSuccessor(ctx *Context) []Finding {
	if ctx.Descriptor == nil {
		return nil
	}
	m := ctx.Descriptor.Metadata
	if (m.Lifecycle != "deprecated" && m.Lifecycle != "retired") || m.ReplacedBy != "" {
		return nil
	}
	return []Finding{{
		Rule:     "DESC-003",
		Severity: Warning,
		Path:     "/metadata/replacedBy",
		Message:  fmt.Sprintf("a %s connector should name its successor in replacedBy", m.Lifecycle),
	}}
}

func checkSecretBinding(ctx *Context) []Finding {
	if ctx.Descriptor == nil {
		return nil
	}
	var findings []Finding
	if k := ctx.Descriptor.Spec.Deployment.Kubernetes; k != nil {
		findings = append(findings, secretParameterFindings("/spec/deployment/kubernetes/parameters", k.Parameters, bindsToSecret,
			"secretRef with a name and a key, or to secretFile with a path")...)
	}
	if e := ctx.Descriptor.Spec.Deployment.External; e != nil {
		findings = append(findings, secretParameterFindings("/spec/deployment/external/parameters", e.Parameters, hostBindsToSecret,
			"secretStore with a name, or to secretFile with a path")...)
	}
	return findings
}

// SecretBindingFindings applies DESC-004 to the descriptor d.
func SecretBindingFindings(d *descriptor.Descriptor) []Finding {
	return checkSecretBinding(&Context{Descriptor: d})
}

// secretParameterFindings reports every secret parameter under base that
// binds is false for, or that has a default; want names the allowed binds.
func secretParameterFindings(base string, params []descriptor.Parameter, binds func(descriptor.Bind) bool, want string) []Finding {
	var findings []Finding
	for i, p := range params {
		if !p.Secret {
			continue
		}
		path := fmt.Sprintf("%s/%d", base, i)
		if !binds(p.Bind) {
			findings = append(findings, errorAt(ruleDesc004, path, "secret parameter %s must bind to %s", p.Name, want))
		}
		if p.HasDefault || p.Default != nil {
			findings = append(findings, errorAt(ruleDesc004, path, "secret parameter %s must not have a default", p.Name))
		}
	}
	return findings
}

func bindsToSecret(b descriptor.Bind) bool {
	if b.Env != "" || b.Image != nil {
		return false
	}
	if b.SecretRef != nil {
		return b.SecretRef.Name != "" && b.SecretRef.Key != ""
	}
	return b.SecretFile != nil && b.SecretFile.Path != ""
}

// hostBindsToSecret reports whether a host parameter binds to the operating
// system's secret store or to a file, and not to an environment variable or a
// configuration key.
func hostBindsToSecret(b descriptor.Bind) bool {
	if b.Env != "" || b.ConfigKey != nil {
		return false
	}
	if b.SecretStore != nil {
		return b.SecretStore.Name != ""
	}
	return b.SecretFile != nil && b.SecretFile.Path != ""
}

func checkSizing(ctx *Context) []Finding {
	if ctx.Descriptor == nil || ctx.Descriptor.Spec.Sizing == nil {
		return nil
	}
	spec := ctx.Descriptor.Spec
	s := spec.Sizing
	findings := replicaFindings(spec)
	if s.Database != nil && !spec.Requirements.Database {
		findings = append(findings, errorAt(ruleDesc006, "/spec/sizing/database", "database sizing needs requirements.database: true"))
	}
	findings = append(findings, containerFindings(ctx.Descriptor)...)
	findings = append(findings, quantityFindings("/spec/sizing/host", hostQuantities(s.Host))...)
	findings = append(findings, quantityFindings("/spec/sizing/storage", storageQuantities(s.Storage))...)
	if s.Database != nil {
		findings = append(findings, quantityFindings("/spec/sizing/database", present(map[string]*string{"initial": s.Database.Initial}))...)
	}
	return findings
}

// replicaFindings checks the replica counts against each other and against
// operations.multipleReplicas.
func replicaFindings(spec descriptor.Spec) []Finding {
	var findings []Finding
	replicas := spec.Sizing.Replicas
	single := spec.Operations.MultipleReplicas != nil && !*spec.Operations.MultipleReplicas
	if ha := replicas.HighAvailability; ha != nil {
		switch {
		case *ha < 2:
			findings = append(findings, errorAt(ruleDesc006, highAvailabilityPath, "highAvailability must be null or at least 2"))
		case *ha < replicas.Minimum:
			findings = append(findings, errorAt(ruleDesc006, highAvailabilityPath, "highAvailability must be at least minimum (%d)", replicas.Minimum))
		case single:
			findings = append(findings, errorAt(ruleDesc006, highAvailabilityPath, "highAvailability must be null when multipleReplicas is false"))
		}
	}
	if single && replicas.Minimum > 1 {
		findings = append(findings, errorAt(ruleDesc006, "/spec/sizing/replicas/minimum", "minimum must be at most 1 when multipleReplicas is false"))
	}
	return findings
}

// containerFindings checks that the sizing containers have distinct names,
// counting both connector aliases as one, and readable quantities.
func containerFindings(d *descriptor.Descriptor) []Finding {
	var findings []Finding
	names := map[string]bool{}
	for i, c := range d.Spec.Sizing.Containers {
		base := fmt.Sprintf("/spec/sizing/containers/%d", i)
		name := c.Name
		if isConnectorSizing(name, d) {
			name = deploy.ConnectorContainerName
		}
		if names[name] {
			findings = append(findings, errorAt(ruleDesc006, base+"/name", "container name %q is used twice (%q and the connector id both name the connector container)", c.Name, deploy.ConnectorContainerName))
		}
		names[name] = true
		findings = append(findings, quantityFindings(base+"/requests", c.Requests)...)
		findings = append(findings, quantityFindings(base+"/limits", c.Limits)...)
	}
	return findings
}

// hostQuantities returns the host quantities that are present, empty ones included.
func hostQuantities(h *descriptor.Host) map[string]string {
	if h == nil {
		return nil
	}
	return present(map[string]*string{"cpu": h.CPU, "memory": h.Memory, "disk": h.Disk})
}

// storageQuantities returns the storage quantities that are present, empty
// ones included.
func storageQuantities(s descriptor.Storage) map[string]string {
	return present(map[string]*string{"ephemeral": s.Ephemeral, "persistent": s.Persistent})
}

// present returns the values of the quantities that are set.
func present(quantities map[string]*string) map[string]string {
	out := map[string]string{}
	for name, value := range quantities {
		if value != nil {
			out[name] = *value
		}
	}
	return out
}

// quantityFindings reports every present quantity that is not a non-negative
// Kubernetes quantity; an empty value is not a quantity.
func quantityFindings(base string, quantities map[string]string) []Finding {
	var findings []Finding
	for _, name := range slices.Sorted(maps.Keys(quantities)) {
		value := quantities[name]
		q, err := resource.ParseQuantity(value)
		switch {
		case err != nil:
			findings = append(findings, errorAt(ruleDesc006, base+descriptor.Pointer(name), "%q is not a Kubernetes quantity", value))
		case q.Sign() < 0:
			findings = append(findings, errorAt(ruleDesc006, base+descriptor.Pointer(name), "%q must not be negative", value))
		}
	}
	return findings
}
