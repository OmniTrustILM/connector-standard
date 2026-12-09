package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/rules"
)

var sample = []rules.Finding{
	{Rule: "LAYOUT-001", Severity: rules.Error, Path: "connector.yaml", Message: "missing"},
	{Rule: "DESC-003", Severity: rules.Warning, Message: "no replacement"},
}

func TestCounts(t *testing.T) {
	errs, warns := Counts(sample)
	if errs != 1 || warns != 1 {
		t.Fatalf("got %d errors, %d warnings", errs, warns)
	}
}

func TestWriteText(t *testing.T) {
	var out bytes.Buffer
	if err := Write(&out, "text", "1.0.0", sample); err != nil {
		t.Fatal(err)
	}
	want := "error LAYOUT-001 connector.yaml: missing\nwarning DESC-003: no replacement\n1 error, 1 warning (rules 1.0.0)\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

func TestWriteTextClean(t *testing.T) {
	var out bytes.Buffer
	if err := Write(&out, "text", "1.0.0", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "0 errors, 0 warnings") {
		t.Fatalf("got %q", out.String())
	}
}

func TestWriteJSONEmptyFindingsIsArray(t *testing.T) {
	var out bytes.Buffer
	if err := Write(&out, "json", "1.0.0", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"findings": []`) {
		t.Fatalf("findings must be an empty array: %s", out.String())
	}
}

func TestWriteJSONKeys(t *testing.T) {
	var out bytes.Buffer
	if err := Write(&out, "json", "1.0.0", sample); err != nil {
		t.Fatal(err)
	}
	var got struct {
		RulesVersion string `json:"rulesVersion"`
		Findings     []struct {
			Rule, Severity, Path, Message string
		} `json:"findings"`
		Errors, Warnings int
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.RulesVersion != "1.0.0" || got.Errors != 1 || got.Warnings != 1 || len(got.Findings) != 2 ||
		got.Findings[0].Rule != "LAYOUT-001" || got.Findings[0].Severity != "error" || got.Findings[0].Path != "connector.yaml" {
		t.Fatalf("unexpected: %+v", got)
	}
}

func TestWriteUnknownFormat(t *testing.T) {
	if err := Write(&bytes.Buffer{}, "xml", "1.0.0", nil); err == nil {
		t.Fatal("expected an error")
	}
}

func TestWriteRules(t *testing.T) {
	all := []rules.Rule{{ID: "X-001", Since: "1.0.0", Summary: "does x"}}
	var text, js bytes.Buffer
	if err := WriteRules(&text, "text", all); err != nil || text.String() != "X-001\t1.0.0\tdoes x\n" {
		t.Fatalf("%v %q", err, text.String())
	}
	if err := WriteRules(&js, "json", all); err != nil || !strings.Contains(js.String(), `"id": "X-001"`) {
		t.Fatalf("%v %q", err, js.String())
	}
	if err := WriteRules(&text, "xml", all); err == nil {
		t.Fatal("expected an error")
	}
}

// failFirstWriter fails its first write and accepts the rest.
type failFirstWriter struct{ writes int }

var errWrite = errors.New("write failed")

func (w *failFirstWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 1 {
		return 0, errWrite
	}
	return len(p), nil
}

func TestWriteTextReturnsTheFirstWriteError(t *testing.T) {
	if err := Write(&failFirstWriter{}, "text", "1.0.0", sample); !errors.Is(err, errWrite) {
		t.Errorf("Write: got %v", err)
	}
	all := []rules.Rule{{ID: "X-001"}, {ID: "X-002"}}
	if err := WriteRules(&failFirstWriter{}, "text", all); !errors.Is(err, errWrite) {
		t.Errorf("WriteRules: got %v", err)
	}
}
