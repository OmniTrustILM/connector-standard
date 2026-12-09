// Package redact removes credentials and query values from URLs before they
// are printed.
package redact

import (
	"net/url"
	"regexp"
)

// URL returns raw without its user information, query and fragment. A value
// that does not parse as a URL is returned as a fixed placeholder.
func URL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<unparseable URL>"
	}
	if u.User != nil {
		u.User = url.User("REDACTED")
	}
	if u.RawQuery != "" {
		u.RawQuery = "REDACTED"
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// urlInText matches a URL up to whitespace, a double quote or an angle
// bracket; an apostrophe is part of it, as credentials may hold one. From the
// query on, it runs to the next whitespace, so a quote in a query value does
// not end it.
var urlInText = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"<>?]+(?:\?\S*)?`)

// Text applies URL to every URL in s.
func Text(s string) string {
	return urlInText.ReplaceAllStringFunc(s, URL)
}
