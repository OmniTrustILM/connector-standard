package rules

import (
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

func TestPROJ001ReportsDifference(t *testing.T) {
	ctx := load(t, "example-authority-connector")
	observed := ctx.Descriptor.Spec.Capabilities
	ctx.Observed = &observed
	if got := check(t, "PROJ-001", ctx); len(got) != 0 {
		t.Fatalf("equal capabilities flagged: %v", got)
	}
	changed := descriptor.Capabilities{V1: &descriptor.V1{FunctionGroups: []descriptor.FunctionGroup{
		{Code: "authorityProvider", Kinds: []string{"EXAMPLE_CA"}}}}}
	ctx.Observed = &changed
	got := check(t, "PROJ-001", ctx)
	if len(got) == 0 {
		t.Fatal("no finding")
	}
	for _, f := range got {
		if f.Path != "/spec/capabilities" || f.Severity != Error || f.Rule != "PROJ-001" {
			t.Errorf("got %+v", f)
		}
	}
}

func TestPROJ002IdMismatch(t *testing.T) {
	ctx := load(t, "example-authority-connector")
	ctx.ObservedID = "example-external-connector"
	got := check(t, "PROJ-002", ctx)
	if len(got) != 1 || got[0].Path != "/metadata/id" || got[0].Severity != Error {
		t.Fatalf("got %v", got)
	}
	ctx.ObservedID = ctx.Descriptor.Metadata.ID
	if got := check(t, "PROJ-002", ctx); len(got) != 0 {
		t.Fatalf("matching id flagged: %v", got)
	}
}

func TestProjectionRulesSkippedWithoutObserved(t *testing.T) {
	ctx := load(t, "example-authority-connector")
	for _, id := range []string{"PROJ-001", "PROJ-002"} {
		if got := check(t, id, ctx); len(got) != 0 {
			t.Errorf("%s: %v", id, got)
		}
	}
	ctx.Descriptor = nil
	ctx.Observed = &descriptor.Capabilities{}
	ctx.ObservedID = "x"
	for _, id := range []string{"PROJ-001", "PROJ-002"} {
		if got := check(t, id, ctx); len(got) != 0 {
			t.Errorf("%s with nil descriptor: %v", id, got)
		}
	}
}
