package rules

import (
	"fmt"

	"github.com/OmniTrustILM/connector-standard/internal/projection"
)

func projectionRules() []Rule {
	return []Rule{
		{ID: "PROJ-001", Since: "1.0.0", Summary: "spec.capabilities equals the projection of the running image", Check: checkCapabilitiesMatchImage},
		{ID: "PROJ-002", Since: "1.0.0", Summary: "the product id reported at /v2/info equals metadata.id", Check: checkObservedID},
	}
}

func checkCapabilitiesMatchImage(ctx *Context) []Finding {
	if ctx.Observed == nil || ctx.Descriptor == nil {
		return nil
	}
	var findings []Finding
	for _, line := range projection.Diff(ctx.Descriptor.Spec.Capabilities, *ctx.Observed) {
		findings = append(findings, Finding{Rule: "PROJ-001", Severity: Error, Path: "/spec/capabilities", Message: line})
	}
	return findings
}

func checkObservedID(ctx *Context) []Finding {
	if ctx.ObservedID == "" || ctx.Descriptor == nil || ctx.ObservedID == ctx.Descriptor.Metadata.ID {
		return nil
	}
	return []Finding{{Rule: "PROJ-002", Severity: Error, Path: "/metadata/id",
		Message: fmt.Sprintf("the connector reports id %q, the descriptor declares %q", ctx.ObservedID, ctx.Descriptor.Metadata.ID)}}
}
