package rules

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

func load(t *testing.T, name string) *Context {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/descriptors/valid/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	d, err := descriptor.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &Context{Raw: raw, Descriptor: d}
}

func TestRunRejectsUnknownVersion(t *testing.T) {
	for _, v := range []string{"9.0.0", "abc", "0.9.0", "1.0.0-rc.1"} {
		if _, err := Run(&Context{}, v); err == nil {
			t.Errorf("Run accepted version %q", v)
		}
	}
}

func TestRunSkipsNewerRules(t *testing.T) {
	ran := map[string]bool{}
	rule := func(id, since string) Rule {
		return Rule{ID: id, Since: since, Check: func(*Context) []Finding {
			ran[id] = true
			return []Finding{{Rule: id, Severity: Error}}
		}}
	}
	got, err := runRules([]Rule{rule("OLD", "1.0.0"), rule("NEW", "1.1.0")}, &Context{}, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if !ran["OLD"] || ran["NEW"] || len(got) != 1 {
		t.Errorf("ran=%v findings=%v", ran, got)
	}
}

func TestRunAppliesDESC007FromRules110(t *testing.T) {
	for version, want := range map[string]bool{"1.0.0": false, "1.1.0": true} {
		ctx := load(t, "example-authority-connector")
		ctx.Descriptor.Spec.Compatibility.Platform = ">=2.0.0 <1.0.0"
		got, err := Run(ctx, version)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(got, func(f Finding) bool { return f.Rule == ruleDesc007 }) != want {
			t.Errorf("rules %s: findings %v", version, got)
		}
	}
}

func TestRunValidDescriptorsHaveNoFindings(t *testing.T) {
	for _, name := range []string{"example-authority-connector", "example-external-connector", "future"} {
		ctx := load(t, name)
		for _, f := range mustRun(t, ctx) {
			if f.Rule == "DESC-001" || f.Rule == "DESC-002" || f.Rule == "DESC-003" || f.Rule == "DESC-004" || f.Rule == "DESC-006" || f.Rule == ruleDesc007 {
				t.Errorf("%s: unexpected %v", name, f)
			}
		}
	}
}

func TestRunSkipsSemanticRulesWhenSchemaFails(t *testing.T) {
	raw := []byte("apiVersion: catalog.otilm.com/v1\nkind: Connector\nspec:\n  compatibility:\n    platform: latest\n")
	d, err := descriptor.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &Context{Raw: raw, Descriptor: d}
	got, err := Run(ctx, Latest)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Descriptor != nil {
		t.Error("descriptor not cleared after schema failure")
	}
	hasSchema := false
	for _, f := range got {
		if f.Rule == "DESC-001" {
			hasSchema = true
		}
		if f.Rule == "DESC-002" {
			t.Errorf("semantic rule ran after schema failure: %v", f)
		}
	}
	if !hasSchema {
		t.Error("no DESC-001 finding")
	}
}

func mustRun(t *testing.T, ctx *Context) []Finding {
	t.Helper()
	got, err := Run(ctx, Latest)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRunEmptyRawReportsNothingFromDescriptorRules(t *testing.T) {
	got, err := Run(&Context{Dir: t.TempDir()}, Latest)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range got {
		if f.Rule != "LAYOUT-001" && f.Rule != "LAYOUT-002" {
			t.Errorf("unexpected finding for a missing descriptor: %v", f)
		}
	}
}

func TestRulesDocListsEveryRule(t *testing.T) {
	raw, err := os.ReadFile("../../docs/rules.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, r := range All() {
		if !strings.Contains(doc, "\n## "+r.ID+"\n") {
			t.Errorf("docs/rules.md has no heading for %s", r.ID)
		}
	}
}
