// Package report prints rule findings as text or JSON.
package report

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/OmniTrustILM/connector-standard/internal/rules"
)

type jsonFinding struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Path     string `json:"path"`
	Message  string `json:"message"`
}

type jsonReport struct {
	RulesVersion string        `json:"rulesVersion"`
	Findings     []jsonFinding `json:"findings"`
	Errors       int           `json:"errors"`
	Warnings     int           `json:"warnings"`
}

// Counts returns the number of error and warning findings.
func Counts(findings []rules.Finding) (errors, warnings int) {
	for _, f := range findings {
		if f.Severity == rules.Error {
			errors++
		} else {
			warnings++
		}
	}
	return errors, warnings
}

// Write prints findings in format "text" or "json".
func Write(w io.Writer, format, rulesVersion string, findings []rules.Finding) error {
	errs, warns := Counts(findings)
	switch format {
	case "text":
		for _, f := range findings {
			if _, err := fmt.Fprintf(w, "%s %s%s: %s\n", f.Severity, f.Rule, pathSuffix(f.Path), f.Message); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintf(w, "%d %s, %d %s (rules %s)\n", errs, plural(errs, "error"), warns, plural(warns, "warning"), rulesVersion)
		return err
	case "json":
		out := jsonReport{RulesVersion: rulesVersion, Findings: make([]jsonFinding, 0, len(findings)), Errors: errs, Warnings: warns}
		for _, f := range findings {
			out.Findings = append(out.Findings, jsonFinding{f.Rule, string(f.Severity), f.Path, f.Message})
		}
		return encodeJSON(w, out)
	}
	return fmt.Errorf("unknown format %q: use text or json", format)
}

// WriteRules lists the rules in format "text" or "json".
func WriteRules(w io.Writer, format string, all []rules.Rule) error {
	switch format {
	case "text":
		for _, r := range all {
			if _, err := fmt.Fprintf(w, "%s\t%s\t%s\n", r.ID, r.Since, r.Summary); err != nil {
				return err
			}
		}
		return nil
	case "json":
		type entry struct {
			ID      string `json:"id"`
			Since   string `json:"since"`
			Summary string `json:"summary"`
		}
		out := make([]entry, 0, len(all))
		for _, r := range all {
			out = append(out, entry{r.ID, r.Since, r.Summary})
		}
		return encodeJSON(w, out)
	}
	return fmt.Errorf("unknown format %q: use text or json", format)
}

func encodeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func pathSuffix(path string) string {
	if path == "" {
		return ""
	}
	return " " + path
}
