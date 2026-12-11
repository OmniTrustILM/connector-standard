package projection

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "info", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFromV1DropsEndpointsAndSorts(t *testing.T) {
	v1, err := FromV1(fixture(t, "example-authority-connector-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(v1.FunctionGroups) == 0 {
		t.Fatal("no groups")
	}
	for i := 1; i < len(v1.FunctionGroups); i++ {
		if v1.FunctionGroups[i-1].Code >= v1.FunctionGroups[i].Code {
			t.Fatalf("groups not sorted: %+v", v1.FunctionGroups)
		}
	}
	if v1.FunctionGroups[0].Code != "authorityProvider" || !reflect.DeepEqual(v1.FunctionGroups[0].Kinds, []string{"EXAMPLE_CA"}) {
		t.Fatalf("unexpected first group: %+v", v1.FunctionGroups[0])
	}
	want := []descriptor.FunctionGroup{
		{Code: "authorityProvider", Kinds: []string{"EXAMPLE_CA"}},
		{Code: "discoveryProvider", Kinds: []string{"EXAMPLE_CA", "EXAMPLE_CA_SCHEDULE"}},
	}
	if !reflect.DeepEqual(v1.FunctionGroups, want) {
		t.Fatalf("got %+v, want %+v", v1.FunctionGroups, want)
	}
}

func TestFromV1MergesDuplicateCodes(t *testing.T) {
	body := `[{"functionGroupCode":"authorityProvider","kinds":["B","A"]},
	{"functionGroupCode":"authorityProvider","kinds":["A","C"]}]`
	v1, err := FromV1([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	want := []descriptor.FunctionGroup{{Code: "authorityProvider", Kinds: []string{"A", "B", "C"}}}
	if !reflect.DeepEqual(v1.FunctionGroups, want) {
		t.Fatalf("got %+v", v1.FunctionGroups)
	}
}

func TestFromV1EmptyIsNil(t *testing.T) {
	v1, err := FromV1([]byte("[]"))
	if err != nil || v1 != nil {
		t.Fatalf("got %v, %v", v1, err)
	}
}

func TestFromV2ReturnsProductID(t *testing.T) {
	v2, id, err := FromV2(fixture(t, "example-v2-connector-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	if id != "example-v2-connector" {
		t.Fatalf("id %q", id)
	}
	var found bool
	for _, i := range v2.Interfaces {
		if i.Code == "authority" && i.Version == "v3" && reflect.DeepEqual(i.Features, []string{"certificateStatusPolling"}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("authority v3 missing: %+v", v2.Interfaces)
	}
}

func TestFromV2MissingFeaturesIsEmpty(t *testing.T) {
	v2, _, err := FromV2([]byte(`{"connector":{"id":"x"},"interfaces":[{"code":"info","version":"v2"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if v2.Interfaces[0].Features == nil || len(v2.Interfaces[0].Features) != 0 {
		t.Fatalf("features %#v", v2.Interfaces[0].Features)
	}
}

func TestFromV2SortsAndDedupes(t *testing.T) {
	v2, _, err := FromV2([]byte(`{"connector":{"id":"x"},"interfaces":[
	{"code":"b","version":"v2","features":["z","a","z"]},{"code":"a","version":"v3"},{"code":"a","version":"v1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, i := range v2.Interfaces {
		got = append(got, i.Code+i.Version)
	}
	if !reflect.DeepEqual(got, []string{"av1", "av3", "bv2"}) {
		t.Fatalf("order %v", got)
	}
	if !reflect.DeepEqual(v2.Interfaces[2].Features, []string{"a", "z"}) {
		t.Fatalf("features %v", v2.Interfaces[2].Features)
	}
}

func TestFromV2NoInterfacesIsNil(t *testing.T) {
	v2, id, err := FromV2([]byte(`{"connector":{"id":"x"},"interfaces":[]}`))
	if err != nil || v2 != nil || id != "x" {
		t.Fatalf("got %v %q %v", v2, id, err)
	}
}

func sample() descriptor.Capabilities {
	return descriptor.Capabilities{
		V1: &descriptor.V1{FunctionGroups: []descriptor.FunctionGroup{
			{Code: "b", Kinds: []string{"Y", "X"}},
			{Code: "a", Kinds: []string{"K", "K"}},
		}},
		V2: &descriptor.V2{Interfaces: []descriptor.Interface{
			{Code: "z", Version: "v1", Features: []string{"f2", "f1"}},
			{Code: "a", Version: "v2"},
		}},
	}
}

func TestNormalizeIsIdempotent(t *testing.T) {
	once := Normalize(sample())
	twice := Normalize(once)
	if !reflect.DeepEqual(once, twice) {
		t.Fatalf("%+v != %+v", once, twice)
	}
}

func TestNormalizeDoesNotMutateInput(t *testing.T) {
	in := sample()
	Normalize(in)
	if !reflect.DeepEqual(in, sample()) {
		t.Fatal("input mutated")
	}
}

func TestNormalizeEmptyGenerationIsNil(t *testing.T) {
	got := Normalize(descriptor.Capabilities{V1: &descriptor.V1{}, V2: &descriptor.V2{}})
	if got.V1 != nil || got.V2 != nil {
		t.Fatalf("%+v", got)
	}
}

func TestDiffIgnoresOrder(t *testing.T) {
	declared := sample()
	observed := descriptor.Capabilities{
		V1: &descriptor.V1{FunctionGroups: []descriptor.FunctionGroup{
			{Code: "a", Kinds: []string{"K"}},
			{Code: "b", Kinds: []string{"X", "Y"}},
		}},
		V2: &descriptor.V2{Interfaces: []descriptor.Interface{
			{Code: "a", Version: "v2", Features: []string{}},
			{Code: "z", Version: "v1", Features: []string{"f1", "f2"}},
		}},
	}
	if d := Diff(declared, observed); len(d) != 0 {
		t.Fatalf("unexpected: %v", d)
	}
}

func TestDiffNamesTheDifference(t *testing.T) {
	declared := descriptor.Capabilities{V1: &descriptor.V1{FunctionGroups: []descriptor.FunctionGroup{
		{Code: "authorityProvider", Kinds: []string{"EXAMPLE_CA", "X"}}}}}
	observed := descriptor.Capabilities{V1: &descriptor.V1{FunctionGroups: []descriptor.FunctionGroup{
		{Code: "authorityProvider", Kinds: []string{"X"}}}}}
	d := Diff(declared, observed)
	if len(d) != 1 || d[0] != "v1 authorityProvider: kind EXAMPLE_CA declared but not observed" {
		t.Fatalf("%v", d)
	}
}

func TestDiffCoversAllKinds(t *testing.T) {
	declared := descriptor.Capabilities{
		V1: &descriptor.V1{FunctionGroups: []descriptor.FunctionGroup{{Code: "g1"}, {Code: "g2", Kinds: []string{"A"}}}},
		V2: &descriptor.V2{Interfaces: []descriptor.Interface{
			{Code: "i", Version: "v1", Features: []string{"f"}}, {Code: "j", Version: "v1"}}},
	}
	observed := descriptor.Capabilities{
		V1: &descriptor.V1{FunctionGroups: []descriptor.FunctionGroup{{Code: "g2", Kinds: []string{"A", "B"}}, {Code: "g3"}}},
		V2: &descriptor.V2{Interfaces: []descriptor.Interface{
			{Code: "i", Version: "v1", Features: []string{"h"}}, {Code: "k", Version: "v2"}}},
	}
	got := strings.Join(Diff(declared, observed), "\n")
	for _, want := range []string{
		"v1 g1: function group declared but not observed",
		"v1 g3: function group observed but not declared",
		"v1 g2: kind B observed but not declared",
		"v2 j v1: interface declared but not observed",
		"v2 k v2: interface observed but not declared",
		"v2 i v1: feature f declared but not observed",
		"v2 i v1: feature h observed but not declared",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestDiffGenerationPresence(t *testing.T) {
	declared := descriptor.Capabilities{V1: &descriptor.V1{FunctionGroups: []descriptor.FunctionGroup{{Code: "g"}}}}
	d := Diff(declared, descriptor.Capabilities{})
	if len(d) != 1 || !strings.Contains(d[0], "g") {
		t.Fatalf("%v", d)
	}
}

func TestMalformedBodyIsAnError(t *testing.T) {
	for _, b := range []string{"{", "[1,2]", `{"a":1}`, "", "null", `[{"kinds":["A"]}]`} {
		if _, err := FromV1([]byte(b)); err == nil {
			t.Errorf("FromV1(%q): no error", b)
		}
	}
	for _, b := range []string{"{", "[1,2]", `{"interfaces":{"a":1}}`, `{"interfaces":[1]}`, `{"connector":[],"interfaces":[]}`, "", "null", `{"interfaces":[{"version":"v1"}]}`, `{"interfaces":[{"code":"a"}]}`, `{"connector":{"id":""},"interfaces":[{"code":"a"}]}`} {
		if _, _, err := FromV2([]byte(b)); err == nil {
			t.Errorf("FromV2(%q): no error", b)
		}
	}
	for b, want := range map[string]string{
		`{"connector":{"id":"x"},"interfaces":[{"version":"v1"}]}`:            "interface 0 has no code",
		`{"connector":{"id":"x"},"interfaces":[{"code":"a"}]}`:                "interface 0 (a) has no version",
		`{"connector":{"id":"x"},"interfaces":[{"code":"a","version":null}]}`: "interface 0 (a) has no version",
		`{"connector":{"id":"x"}}`:                                            "interfaces is missing",
		`{"connector":{"id":"x"},"interfaces":null}`:                          "interfaces is missing",
	} {
		if _, _, err := FromV2([]byte(b)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("FromV2(%s): got %v, want %q", b, err, want)
		}
	}
}

func TestDiffKeepsCodeAndVersionApart(t *testing.T) {
	declared := descriptor.Capabilities{V2: &descriptor.V2{Interfaces: []descriptor.Interface{{Code: "acme", Version: "health v2"}}}}
	observed := descriptor.Capabilities{V2: &descriptor.V2{Interfaces: []descriptor.Interface{{Code: "acme health", Version: "v2"}}}}
	if d := Diff(declared, observed); len(d) != 2 {
		t.Fatalf("want both interfaces reported, got %v", d)
	}
}
