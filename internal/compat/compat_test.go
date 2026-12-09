package compat

import (
	"encoding/json"
	"os"
	"testing"
)

func TestVectors(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/compat-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Range     string `json:"range"`
		Version   string `json:"version"`
		Satisfies bool   `json:"satisfies"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) == 0 {
		t.Fatal("no vectors")
	}
	for _, v := range vectors {
		got, err := Satisfies(v.Range, v.Version)
		if err != nil {
			t.Errorf("Satisfies(%q, %q): %v", v.Range, v.Version, err)
			continue
		}
		if got != v.Satisfies {
			t.Errorf("Satisfies(%q, %q) = %v, want %v", v.Range, v.Version, got, v.Satisfies)
		}
	}
}

func TestParseRangeRejectsGarbage(t *testing.T) {
	for _, expr := range []string{"2.x.y.z", "", "latest"} {
		if err := ParseRange(expr); err == nil {
			t.Errorf("ParseRange(%q) accepted", expr)
		}
	}
	if err := ParseRange("^2.20.0"); err != nil {
		t.Errorf("ParseRange(^2.20.0): %v", err)
	}
}

func TestSatisfiesRejectsBadInput(t *testing.T) {
	if _, err := Satisfies("^2.20.0", "abc"); err == nil {
		t.Error("bad version accepted")
	}
	if _, err := Satisfies("latest", "2.20.0"); err == nil {
		t.Error("bad range accepted")
	}
}
