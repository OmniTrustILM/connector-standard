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

func descriptorRules() []Rule {
	return []Rule{
		{ID: schemaRuleID, Since: "1.0.0", Summary: "the descriptor validates against the connector schema", Check: checkSchema},
		{ID: "DESC-002", Since: "1.0.0", Summary: "compatibility ranges parse", Check: checkRanges},
		{ID: "DESC-003", Since: "1.0.0", Summary: "a deprecated or retired connector names its successor", Check: checkSuccessor},
		{ID: "DESC-004", Since: "1.0.0", Summary: "a secret parameter binds to a Secret reference and has no default", Check: checkSecretBinding},
		{ID: "DESC-005", Since: "1.0.0", Summary: "the icon is a small, safe, square SVG or PNG inside the repository", Check: checkIcon},
		{ID: "DESC-006", Since: "1.0.0", Summary: "sizing is consistent and readable by the calculator", Check: checkSizing},
	}
}

func errorAt(rule, path, format string, args ...any) Finding {
	return Finding{Rule: rule, Severity: Error, Path: path, Message: fmt.Sprintf(format, args...)}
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

func checkRanges(ctx *Context) []Finding {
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
		if err := compat.ParseRange(r.expr); err != nil {
			findings = append(findings, errorAt("DESC-002", "/spec/compatibility/"+r.field, "%v", err))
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
	if ctx.Descriptor == nil || ctx.Descriptor.Spec.Deployment.Kubernetes == nil {
		return nil
	}
	var findings []Finding
	for i, p := range ctx.Descriptor.Spec.Deployment.Kubernetes.Parameters {
		if !p.Secret {
			continue
		}
		path := fmt.Sprintf("/spec/deployment/kubernetes/parameters/%d", i)
		if !bindsToSecret(p.Bind) {
			findings = append(findings, errorAt("DESC-004", path,
				"secret parameter %s must bind to secretRef with a name and a key, or to secretFile with a path", p.Name))
		}
		if p.Default != nil {
			findings = append(findings, errorAt("DESC-004", path, "secret parameter %s must not have a default", p.Name))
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

func checkSizing(ctx *Context) []Finding {
	if ctx.Descriptor == nil || ctx.Descriptor.Spec.Sizing == nil {
		return nil
	}
	spec := ctx.Descriptor.Spec
	s := spec.Sizing
	var findings []Finding
	add := func(path, format string, args ...any) {
		findings = append(findings, errorAt("DESC-006", path, format, args...))
	}

	replicas := s.Replicas
	single := spec.Operations.MultipleReplicas != nil && !*spec.Operations.MultipleReplicas
	if ha := replicas.HighAvailability; ha != nil {
		switch {
		case *ha < 2:
			add("/spec/sizing/replicas/highAvailability", "highAvailability must be null or at least 2")
		case *ha < replicas.Minimum:
			add("/spec/sizing/replicas/highAvailability", "highAvailability must be at least minimum (%d)", replicas.Minimum)
		case single:
			add("/spec/sizing/replicas/highAvailability", "highAvailability must be null when multipleReplicas is false")
		}
	}
	if single && replicas.Minimum > 1 {
		add("/spec/sizing/replicas/minimum", "minimum must be at most 1 when multipleReplicas is false")
	}

	if s.Host != nil && len(s.Containers) > 0 {
		add("/spec/sizing/host", "host and containers exclude each other")
	}
	if s.Database != nil && !spec.Requirements.Database {
		add("/spec/sizing/database", "database sizing needs requirements.database: true")
	}

	names := map[string]bool{}
	for i, c := range s.Containers {
		base := fmt.Sprintf("/spec/sizing/containers/%d", i)
		name := c.Name
		if isConnectorSizing(name, ctx.Descriptor) {
			name = deploy.ConnectorContainerName
		}
		if names[name] {
			add(base+"/name", "container name %q is used twice (%q and the connector id both name the connector container)", c.Name, deploy.ConnectorContainerName)
		}
		names[name] = true
		findings = append(findings, quantityFindings(base+"/requests", c.Requests)...)
		findings = append(findings, quantityFindings(base+"/limits", c.Limits)...)
	}
	findings = append(findings, quantityFindings("/spec/sizing/host", hostQuantities(s.Host))...)
	findings = append(findings, quantityFindings("/spec/sizing/storage", storageQuantities(s.Storage))...)
	if s.Database != nil {
		findings = append(findings, quantityFindings("/spec/sizing/database", present(map[string]*string{"initial": s.Database.Initial}))...)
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
			findings = append(findings, errorAt("DESC-006", base+descriptor.Pointer(name), "%q is not a Kubernetes quantity", value))
		case q.Sign() < 0:
			findings = append(findings, errorAt("DESC-006", base+descriptor.Pointer(name), "%q must not be negative", value))
		}
	}
	return findings
}
