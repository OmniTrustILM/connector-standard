package compat

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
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
		got, err := satisfies(v.Range, v.Version)
		if err != nil {
			t.Errorf("Satisfies(%q, %q): %v", v.Range, v.Version, err)
			continue
		}
		if got != v.Satisfies {
			t.Errorf("Satisfies(%q, %q) = %v, want %v", v.Range, v.Version, got, v.Satisfies)
		}
	}
}

func TestParseRangeChecksSyntaxOnly(t *testing.T) {
	for _, expr := range []string{">=2.0.0 <1.0.0", strings.Repeat(">=1.0.0 ", maxVersions+1)} {
		if err := ParseRange(expr); err != nil {
			t.Errorf("ParseRange(%q): %v", expr, err)
		}
	}
}

func TestCheckRangeAtLargestComponents(t *testing.T) {
	const largest = "18446744073709551615"
	for _, expr := range []string{">=" + largest + ".0.0", ">=0." + largest + ".0", ">=0.0." + largest, largest + "." + largest + "." + largest} {
		if err := CheckRange(expr); err != nil {
			t.Errorf("CheckRange(%q): %v", expr, err)
		}
	}
	if err := CheckRange(">" + largest + "." + largest + "." + largest); err == nil {
		t.Error("CheckRange accepted a range above the largest version")
	}
}

func TestParseRangeRejectsGarbage(t *testing.T) {
	for _, expr := range []string{"2.x.y.z", "", " ", "latest"} {
		if err := ParseRange(expr); err == nil {
			t.Errorf("ParseRange(%q) accepted", expr)
		}
	}
	if err := ParseRange("^2.20.0"); err != nil {
		t.Errorf("ParseRange(^2.20.0): %v", err)
	}
}

func TestCheckRangeRejectsEmptyRanges(t *testing.T) {
	for _, expr := range []string{">=2.0.0 <1.0.0", ">=2.0.0, <1.0.0", ">1.0.0 <=1.0.0", ">=1.0.0 <1.0.0", ">=2.0.0 <2.0.0-rc.1", ">=2.0.0 <1.0.0 || >3.0.0 <3.0.0", ">=2.0.0 <1", "^2.0.0 <1.0.0", "~2.1.0 >=2.2", "2.x <2.0.0", "1.2.3 - 1.4.0 >1.4.0"} {
		if err := CheckRange(expr); err == nil {
			t.Errorf("CheckRange(%q) accepted a range no version satisfies", expr)
		}
	}
	for _, expr := range []string{">=1.0.0 <=1.0.0", ">=2.0.0 <1.0.0 || ^3.0.0", ">=2.0.0-rc.1 <2.0.0", ">1.0.0-alpha <1.0.0-alpha.1", ">=1.2.x-alpha <1.2.0", "^1.2.x-beta <1.2.0", ">1.0.0-xyz <1.0.0-xz", ">1.0.0 <1.0.1-rc.1", ">1 <2.0.0-rc.1", "<0.0.0-rc.1", ">=1.29.0 <2", "1.0.0 - 2.0.0", "<1.0.0 >=0.9.0"} {
		if err := CheckRange(expr); err != nil {
			t.Errorf("CheckRange(%q): %v", expr, err)
		}
	}
}

func TestSatisfiesRejectsBadInput(t *testing.T) {
	if _, err := satisfies("^2.20.0", "abc"); err == nil {
		t.Error("bad version accepted")
	}
	if _, err := satisfies("latest", "2.20.0"); err == nil {
		t.Error("bad range accepted")
	}
}

// satisfies reports whether version lies within the range expr. A pre-release
// build is compared by its release version, so 2.21.0-rc.1 counts as 2.21.0.
func satisfies(expr, version string) (bool, error) {
	constraint, err := semver.NewConstraint(expr)
	if err != nil {
		return false, fmt.Errorf("version range %q: %w", expr, err)
	}
	v, err := semver.NewVersion(version)
	if err != nil {
		return false, fmt.Errorf("version %q: %w", version, err)
	}
	release, err := v.SetPrerelease("")
	if err != nil {
		return false, err
	}
	release, err = release.SetMetadata("")
	if err != nil {
		return false, err
	}
	return constraint.Check(&release), nil
}

func TestCheckRangeRefusesTooManyVersions(t *testing.T) {
	expr := strings.Repeat(">2.0.0 <1.0.0 || ", 1000) + ">=1.0.0"
	if err := CheckRange(expr); err == nil || !strings.Contains(err.Error(), "versions") {
		t.Errorf("got %v", err)
	}
}

func TestCheckAffectedRangeIncludesPreReleases(t *testing.T) {
	if err := CheckRange(">1.0.0 <1.0.1"); err == nil {
		t.Error("CheckRange accepted a range only pre-releases satisfy")
	}
	if err := CheckAffectedRange(">1.0.0 <1.0.1"); err != nil {
		t.Error(err)
	}
	if err := CheckAffectedRange(">=2.0.0 <1.0.0"); err == nil {
		t.Error("accepted an empty range")
	}
}
