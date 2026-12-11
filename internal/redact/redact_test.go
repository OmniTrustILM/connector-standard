package redact

import (
	"strings"
	"testing"
)

func TestURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:8080":                   "http://localhost:8080",
		"https://user:secret@host/path":           "https://REDACTED@host/path",
		"https://host/index.yaml?sig=abc&exp=1#x": "https://host/index.yaml?REDACTED",
		"http://host:bad port":                    "<unparseable URL>",
		"oci://registry.example.com/charts/lib":   "oci://registry.example.com/charts/lib",
	} {
		if got := URL(in); got != want {
			t.Errorf("URL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTextRedactsPastAnApostrophe(t *testing.T) {
	for in, want := range map[string]string{
		"Error: https://user:prefix's3cr3t@charts.example.com/index.yaml: 401":        "Error: https://REDACTED@charts.example.com/index.yaml: 401",
		"Error: https://charts.example.com/index.yaml?sig=ab'c0ffee&exp=1 : 403":      "Error: https://charts.example.com/index.yaml?REDACTED : 403",
		`Error: https://charts.example.com/index.yaml?token=prefix"SECRET_SUFFIX 403`: "Error: https://charts.example.com/index.yaml?REDACTED 403",
	} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTextRedactsMalformedCredentialsWithAQuote(t *testing.T) {
	for _, in := range []string{
		`Error: https://user:prefix"SECRET_SUFFIX@charts.example.com/index.yaml: 401`,
		`parse "https://user:prefix\"SECRET_SUFFIX@charts.example.com/index.yaml": net/url: invalid userinfo`,
	} {
		if got := Text(in); strings.Contains(got, "SECRET_SUFFIX") || strings.Contains(got, "prefix") {
			t.Errorf("Text(%q) = %q, leaks the password", in, got)
		}
	}
}

func TestText(t *testing.T) {
	in := `failed to fetch https://charts.example.com/lib-1.0.0.tgz?X-Sig=secret : 403 from "http://u:p@h/x"`
	want := `failed to fetch https://charts.example.com/lib-1.0.0.tgz?REDACTED : 403 from "http://REDACTED@h/x"`
	if got := Text(in); got != want {
		t.Errorf("Text = %q, want %q", got, want)
	}
}
